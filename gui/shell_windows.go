//go:build windows

package gui

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/iyear/tdl/pkg/consts"
)

// Windows 侧实现：WebView2 窗口 + 浏览器兜底。
//
// 依赖 github.com/jchv/go-webview2（纯 Go，CGO_ENABLED=0 可交叉编译）。
// 它在 Win32 消息循环里跑 WebView2，窗口尺寸/最小尺寸/居中都在库内处理。

var (
	user32                            = windows.NewLazySystemDLL("user32.dll")
	shell32                           = windows.NewLazySystemDLL("shell32.dll")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procShellExecuteW                 = shell32.NewProc("ShellExecuteW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procGetWindowThreadProcessId      = user32.NewProc("GetWindowThreadProcessId")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	gdi32                             = windows.NewLazySystemDLL("gdi32.dll")
	procGetDeviceCaps                 = gdi32.NewProc("GetDeviceCaps")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
)

const (
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 是 -4（Win10 1703+）。
	dpiAwarenessContextPerMonitorV2 = ^uintptr(3)
	// CREATE_NO_WINDOW：不给子进程开控制台窗口（GUI 程序里 exec 的标配）。
	createNoWindow = 0x08000000
	swShowNormal   = 1

	// LOGPIXELSX 是 GetDeviceCaps 的「每逻辑英寸的水平像素数」，96 = 100%。
	logPixelsX = 88
)

// windowInitTimeout 是「窗口多久没就绪就放弃」的阈值。
// WebView2 正常创建控制器是几百毫秒到一两秒；但首次运行要建用户数据目录、
// 还要过杀毒软件的实时扫描，冷启动给到 15 秒太紧（会被误判成卡死，
// 窗口刚建好就被关掉、退回浏览器）。这里放宽到 30 秒。
const windowInitTimeout = 30 * time.Second

// runWindow 创建 WebView2 窗口并阻塞到窗口关闭。
// 开不了窗口（Runtime 缺失/初始化失败/wine）时返回 errWebViewUnavailable，
// 交给 shell.go 退回浏览器，而不是让进程无声退出。
func runWindow(rawURL string, opt WindowOptions) error {
	enableDPIAwareness()
	redirectStdLog()

	// 以前这里写着「上次开窗口没成功，24 小时内就直接走浏览器」。实测体验很糟：
	// 只要成功过一次失败（例如首次初始化被杀毒软件拖慢、或者用户中途关过窗口），
	// 之后每次双击都只出浏览器，用户会以为「这软件本来就没有窗口」。
	// 现在改成每次都真的重试窗口，历史失败只写进日志，方便排查。
	// --window 因此不再改变行为，只多写一行日志（见 cmd/gui.go 的帮助文本）。
	if st, bad := lastWindowStartFailed(); bad {
		reason := st.Reason
		if reason == "" {
			reason = "初始化未完成"
		}
		logf("上次窗口启动没成功（%s），这次仍然重试窗口", reason)
	} else if opt.Force {
		logf("指定了 --window，强制尝试窗口")
	}

	// 先自己确认 Runtime 在不在，再交给库。
	// 库在 Runtime 缺失时可能长时间卡住（等 Edge Update 回调），双击后表现为「没反应」；
	// 这里提前判定，缺少就直接走浏览器兜底，几十毫秒出结果。
	ver := webview2RuntimePath()
	if ver == "" {
		// 记一笔状态，方便用户/支持者看日志时知道这次也试过了。
		writeWindowState(windowState{
			StartedAt: time.Now().Unix(),
			Reason:    "没有检测到 Microsoft Edge WebView2 Runtime",
		})
		return fmt.Errorf("%w：没有检测到 Microsoft Edge WebView2 Runtime", errWebViewUnavailable)
	}
	logf("检测到 WebView2 Runtime：%s", ver)

	started := time.Now()
	writeWindowState(windowState{StartedAt: started.Unix()})

	// 逻辑尺寸 → 物理像素：页面 CSS 视口才会等于 opt.Width/opt.Height。
	dpi := systemDPI()
	winW := scaleForDPI(opt.Width, dpi)
	winH := scaleForDPI(opt.Height, dpi)
	minW := scaleForDPI(MinWidth, dpi)
	minH := scaleForDPI(MinHeight, dpi)
	logf("开始创建窗口 %dx%d（逻辑 %dx%d，DPI %d）", winW, winH, opt.Width, opt.Height, dpi)

	webview2.ResetFatal()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     opt.Debug,
		AutoFocus: true,
		DataPath:  webview2DataPath(),
		WindowOptions: webview2.WindowOptions{
			Title:  opt.Title,
			Width:  uint(winW),
			Height: uint(winH),
			Center: true,
		},
	})
	if w == nil {
		reason := "WebView2 初始化失败"
		if err := webview2.FatalError(); err != nil {
			reason = err.Error()
		}
		writeWindowState(windowState{StartedAt: started.Unix(), Reason: reason})
		logf("创建窗口失败：%s", reason)
		return fmt.Errorf("%w：%s（Win10/11 可安装 Microsoft Edge WebView2 Runtime 后重试）", errWebViewUnavailable, reason)
	}
	defer w.Destroy()

	// 窗口句柄到手：回写单实例锁，第二个实例就能直接激活这个窗口。
	hwnd := uintptr(w.Window())
	noteRunningMode(modeWindow)
	rewriteLockMode(modeWindow, hwnd)

	// 少数情况下窗口句柄有了、但 WebView2 环境随后创建失败；这时不能再
	// Navigate（会打到还没就绪的 webview），直接关窗退回浏览器。
	if err := webview2.FatalError(); err != nil {
		writeWindowState(windowState{StartedAt: started.Unix(), Reason: err.Error()})
		logf("窗口创建后初始化失败：%v", err)
		return fmt.Errorf("%w：%v", errWebViewUnavailable, err)
	}

	// 托盘 + 关闭询问。
	//
	// 顺序很关键：这里只挂钩子（纯赋值，不需要窗口线程），图标本身要等
	// 消息循环真正跑起来之后再建——Run() 之前 Dispatch 出去的任务没人处理，
	// 同步等只会白等到超时（实测会卡 5 秒才继续，日志顺序也乱）。
	installTrayHooks(w, opt)
	startTrayIcon(w, opt, started)

	w.SetSize(minW, minH, webview2.HintMin)
	w.SetTitle(opt.Title)
	w.Navigate(rawURL)

	// 监视就绪：卡住就主动关窗，让上层退回浏览器。
	go watchWindowReady(w, started)

	// /api/quit：界面里的「退出」按钮。Terminate 只是往 UI 线程投一条 WM_QUIT，
	// 任何 goroutine 调用都安全（watchWindowReady 已经这么用了）。
	go func() {
		<-quitting()
		logf("收到退出请求，关闭窗口")
		w.Terminate()
	}()

	w.Run()

	// Run 已返回：区分「用户关窗」「库内部致命错误」「就绪超时」。
	if err := webview2.FatalError(); err != nil {
		writeWindowState(windowState{StartedAt: started.Unix(), Reason: err.Error()})
		logf("窗口运行出错：%v", err)
		return fmt.Errorf("%w：%v", errWebViewUnavailable, err)
	}
	if !w.Ready() {
		writeWindowState(windowState{StartedAt: started.Unix(), Reason: "窗口初始化超时"})
		return fmt.Errorf("%w：窗口 %s 内没有就绪（WebView2 初始化卡住）", errWebViewUnavailable, windowInitTimeout)
	}
	// 窗口要没了：锁里的 HWND 必须清掉，否则第二个实例会对着一个死句柄
	// 以为「已有窗口」而什么都不做。
	rewriteLockMode(modeWindow, 0)
	logf("窗口已关闭（运行 %s）", time.Since(started).Round(time.Second))
	return nil
}

// installTrayHooks 挂上「点标题栏 × 」的询问钩子。
//
// 只赋值，不需要窗口线程，所以在 Run() 之前调用是安全的：用户不可能在
// 消息循环跑起来之前点到 ×。
//
// 托盘装不上（被系统策略禁用）时不会硬顶：三选一里没有「隐藏到托盘」，
// 直接退出，避免选了托盘却真的退出。
func installTrayHooks(w webview2.WebView, opt WindowOptions) {
	if opt.NoTray {
		logf("--no-tray：不创建托盘图标，关闭窗口直接退出")
		return
	}

	w.SetCloseHook(func() bool {
		if closeAskSuppressed() {
			logf("关闭窗口（用户已选择退出，不再询问）")
			return false
		}
		switch resolveCloseAction(currentTray() != nil) {
		case closeActionTray:
			logf("关闭窗口 → 隐藏到托盘，程序继续运行")
			w.ShowWindow(false)
			return true // 吞掉这次关闭
		case closeActionExit:
			logf("关闭窗口 → 直接退出程序")
			if t := currentTray(); t != nil {
				t.remove()
			}
			return false // 走默认 DestroyWindow
		default:
			logf("关闭窗口 → 用户取消了")
			return true
		}
	})
}

// startTrayIcon 在消息循环跑起来之后创建托盘图标。
//
// 必须等 Run() 开始处理消息：Dispatch 只是把任务塞进队列 + 投一条 WM_APP，
// 没有人泵消息就永远不会执行。所以这里用后台 goroutine 等「窗口就绪」再建，
// 而不是同步阻塞主流程。
func startTrayIcon(w webview2.WebView, opt WindowOptions, started time.Time) {
	if opt.NoTray {
		return
	}

	hwnd := uintptr(w.Window())

	go func() {
		// 等窗口就绪（最多 windowInitTimeout，和 watchWindowReady 同一个上限）。
		deadline := time.Now().Add(windowInitTimeout)
		for time.Now().Before(deadline) {
			if w.Ready() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		var t *tray
		done := make(chan struct{})
		w.Dispatch(func() {
			t = newTray(windows.Handle(hwnd), opt.Title+"（右键菜单可退出）")
			if t != nil && t.added {
				logf("托盘图标已添加")
			} else {
				logf("托盘图标添加失败（可能被系统策略禁用），关闭窗口将直接退出")
				t = nil
			}
			close(done)
		})
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			logf("等待托盘图标创建超时，关闭窗口将直接退出")
			return
		}
		if t == nil {
			return
		}

		setCurrentTray(t)
		setTrayActions(
			func() { // 左键单击图标：把窗口叫回来
				logf("托盘图标左键 → 显示主窗口")
				w.Dispatch(func() {
					w.ShowWindow(true)
					_, _, _ = procSetForegroundWindow.Call(hwnd)
				})
			},
			func(id int) {
				switch id {
				case trayCmdShow:
					logf("托盘菜单 → 显示主窗口")
					w.Dispatch(func() {
						w.ShowWindow(true)
						_, _, _ = procSetForegroundWindow.Call(hwnd)
					})
				case trayCmdHide:
					logf("托盘菜单 → 隐藏到托盘")
					w.Dispatch(func() { w.ShowWindow(false) })
				case trayCmdQuit:
					logf("托盘菜单 → 退出程序")
					t.quitProgram(w)
				}
			},
		)

		// 托盘回调消息从窗口过程漏下来，这里接住。
		w.SetMessageHook(func(_ uintptr, msg, wp, lp uintptr) (uintptr, bool) {
			return t.handleMessage(msg, wp, lp)
		})
	}()
}

// currentTray 返回当前托盘图标（可能还没建好，返回 nil）。
var (
	currentTrayMu sync.Mutex
	currentTrayV  *tray
)

func setCurrentTray(t *tray) {
	currentTrayMu.Lock()
	currentTrayV = t
	currentTrayMu.Unlock()
}

// askCloseDialogParent 返回关闭询问框的父窗口句柄。
//
// 用托盘那份 hwnd（就是主窗口）当父：对话框会居中挂在主窗口上，并且是模态的。
// 没有托盘时返回 0，对话框居中到屏幕——不影响功能。
func askCloseDialogParent() windows.Handle {
	if t := currentTray(); t != nil {
		return t.hwnd
	}
	return 0
}

func currentTray() *tray {
	currentTrayMu.Lock()
	defer currentTrayMu.Unlock()
	return currentTrayV
}


// quitProgram 从托盘菜单真正退出：先撤图标再结束消息循环。
func (t *tray) quitProgram(w webview2.WebView) {
	t.remove()
	RequestQuit("托盘菜单退出")
	w.Terminate()
}

// closeAction 是关闭询问的结果。
type closeAction int

const (
	closeActionCancel closeAction = iota // 什么都不做，窗口留着
	closeActionTray                      // 隐藏到托盘
	closeActionExit                      // 直接退出
)

// resolveCloseAction 弹「隐藏到托盘 / 退出程序 / 取消」三选一。
func resolveCloseAction(trayAvailable bool) closeAction {
	// 托盘不可用时别问：用户选了「托盘」却发现程序真退出了，比不问更糟。
	if !trayAvailable {
		return closeActionExit
	}
	switch askCloseChoice(askCloseDialogParent()) {
	case closeChoiceTray:
		return closeActionTray
	case closeChoiceExit:
		return closeActionExit
	default:
		return closeActionCancel
	}
}

// watchWindowReady 在后台等窗口就绪：就绪就补写状态，超时就主动结束消息循环。
//
// 后台 goroutine 不能直接 DestroyWindow，这里用 Terminate（投递 WM_QUIT 到 UI 线程）。
func watchWindowReady(w webview2.WebView, started time.Time) {
	deadline := time.Now().Add(windowInitTimeout)
	for time.Now().Before(deadline) {
		if w.Ready() {
			writeWindowState(windowState{StartedAt: started.Unix(), ReadyAt: time.Now().Unix()})
			logf("窗口已就绪（%d ms）", time.Since(started).Milliseconds())
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	logf("窗口在 %s 内没有就绪，主动关窗并改用浏览器", windowInitTimeout)
	w.Terminate()
}

// webview2DataPath 返回 WebView2 的用户数据目录：%LOCALAPPDATA%\tdl\WebView2。
//
// 显式指定比库默认的 %APPDATA%\<exe 名> 更稳：一是 LOCALAPPDATA 不会被
// 漫游配置/组策略重定向，二是目录名固定，不会随 exe 改名产生一堆残留。
//
// 便携模式（consts.Portable：TDL_DATA_DIR 或 exe 旁边的 portable.txt）例外：
// 绿色版承诺「除了自己的文件夹，哪里都不写」，所以改到 <dataDir>/WebView2。
func webview2DataPath() string {
	if consts.Portable {
		dir := filepath.Join(consts.DataDir, "WebView2")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logf("创建 WebView2 数据目录失败（将用库默认值）：%v", err)
			return ""
		}
		logf("便携模式：WebView2 用户数据目录=%s", dir)
		return dir
	}

	base := os.Getenv("LOCALAPPDATA")
	if strings.TrimSpace(base) == "" {
		base = os.Getenv("APPDATA")
	}
	if strings.TrimSpace(base) == "" {
		return ""
	}
	dir := filepath.Join(base, "tdl", "WebView2")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logf("创建 WebView2 数据目录失败（将用库默认值）：%v", err)
		return ""
	}
	return dir
}

// activateExisting 把已经存在的窗口提到前台。
//
// 返回 false 表示激活不了（句柄已死、句柄被别的进程复用了），
// 调用方据此退回「开浏览器」。
//
// IsWindow 只能确认句柄有效，不能确认它属于谁；而 acquireInstanceLock 里的
// /api/health 探测只能证明「那个实例还活着」，不能证明「锁里记的 HWND 还是它的」。
// 所以还要用 GetWindowThreadProcessId 比一下进程号：句柄被复用时宁可多开一个
// 浏览器标签页，也不要把别人的窗口（资源管理器、记事本）抢到前台来。
func activateExisting(info *lockInfo) bool {
	if info == nil || info.HWND == 0 {
		return false
	}
	hwnd := windows.HWND(info.HWND)
	if !windows.IsWindow(hwnd) {
		logf("锁文件里的窗口句柄 %d 已失效，改用浏览器", info.HWND)
		return false
	}

	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	if pid != 0 && pid != uint32(info.PID) {
		logf("窗口句柄 %d 属于进程 %d（锁里记的是 %d），改用浏览器", info.HWND, pid, info.PID)
		return false
	}

	if err := procShowWindow.Find(); err != nil {
		logf("user32!ShowWindow 不可用：%v", err)
		return false
	}
	if err := procSetForegroundWindow.Find(); err != nil {
		logf("user32!SetForegroundWindow 不可用：%v", err)
		return false
	}

	// SW_RESTORE：最小化时还原，正常状态等价于显示。
	_, _, _ = procShowWindow.Call(uintptr(hwnd), windows.SW_RESTORE)
	r, _, _ := procSetForegroundWindow.Call(uintptr(hwnd))
	// SetForegroundWindow 会被前台锁挡掉（返回 0）；窗口已经显示出来了，
	// 用户能从任务栏点到，不算激活失败。
	if r == 0 {
		logf("SetForegroundWindow 未获授权（窗口已恢复显示，任务栏可点）")
	}
	logf("已激活已有窗口（hwnd=%d pid=%d）", info.HWND, info.PID)
	return true
}

// enableDPIAwareness 声明 Per-Monitor V2 DPI 感知。
//
// manifest 里已经写了 permonitorv2，正常情况下这里会返回 FALSE（已设置过，无权再改），
// 属预期；没有 manifest 的构建（例如 go run）也能靠这次调用拿到正确的缩放，失败忽略。
// enableDPIAwareness 声明本进程是「per-monitor v2 DPI 感知」。
//
// 必须在建窗口之前调用：不声明的话 Windows 会把窗口当作 96 DPI 的老程序，
// 在 125%/150% 缩放的机器上把整块界面位图拉伸，字体发虚。
func enableDPIAwareness() {
	if err := procSetProcessDpiAwarenessContext.Find(); err == nil {
		if r, _, _ := procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorV2); r != 0 {
			return
		}
	}
	if err := procSetProcessDPIAware.Find(); err == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}

// systemDPI 返回主显示器当前的 DPI（96 = 100%，120 = 125%，144 = 150%）。
//
// 为什么要问这个：go-webview2 的 Width/Height 是裸物理像素，而页面里的 CSS
// 像素要除以缩放比。125% 缩放下窗口开 1280 物理像素，CSS 视口只有 1024px，
// 会掉进 style.css 的 1120px 断点、侧边栏文字被折叠掉——看起来就像「界面坏了」。
// 所以窗口尺寸必须先按 DPI 放大，页面才拿到期望的逻辑宽度。
func systemDPI() int {
	// Win10 1607+ 有 GetDpiForSystem，直接给系统 DPI。
	if err := procGetDpiForSystem.Find(); err == nil {
		if r, _, _ := procGetDpiForSystem.Call(); r >= 96 {
			return int(r)
		}
	}
	// 老系统退回 GetDeviceCaps(LOGPIXELSX)。
	if err := procGetDC.Find(); err == nil {
		if hdc, _, _ := procGetDC.Call(0); hdc != 0 {
			defer func() { _, _, _ = procReleaseDC.Call(0, hdc) }()
			if err := procGetDeviceCaps.Find(); err == nil {
				if r, _, _ := procGetDeviceCaps.Call(hdc, logPixelsX); r >= 96 {
					return int(r)
				}
			}
		}
	}
	return 96
}

// scaleForDPI 把逻辑像素换算成窗口需要的物理像素。
//
// 上限 2 倍：4K + 200% 缩放的机器上再往上放大，窗口会超出屏幕，
// 反而不如让系统自己缩放页面。
func scaleForDPI(logical int, dpi int) int {
	if dpi <= 96 || logical <= 0 {
		return logical
	}
	scaled := (logical*dpi + 48) / 96 // +48 做四舍五入
	if scaled > logical*2 {
		scaled = logical * 2
	}
	return scaled
}

// redirectStdLog 把标准库 log 的输出接到 gui.log。
//
// 目的：go-webview2 内部有几处 log.Fatal，windowsgui 构建没有 stderr，不重定向就
// 完全看不到它为什么退出；重定向后至少能在日志里找到原因。
func redirectStdLog() {
	f := logFileHandle()
	if f == nil {
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)
}

// openInBrowser 用系统默认浏览器打开 URL。
//
// 优先 rundll32 url.dll,FileProtocolHandler（规范指定，不经过 cmd.exe），
// 失败再退 ShellExecuteW。两条路都是 argv 传参，没有 shell 拼接，无法注入。
func openInBrowser(rawURL string) error {
	if err := rundll32Open(rawURL); err != nil {
		logf("rundll32 打开浏览器失败：%v，改用 ShellExecuteW", err)
	} else {
		return nil
	}
	return shellExecuteOpen(rawURL)
}

// rundll32Open 调 `rundll32.exe url.dll,FileProtocolHandler <url>`。
func rundll32Open(rawURL string) error {
	exe := "rundll32.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "rundll32.exe")
		if _, err := os.Stat(p); err == nil {
			exe = p
		}
	}

	cmd := exec.Command(exe, "url.dll,FileProtocolHandler", rawURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return err
	}
	// 不阻塞调用方，但必须有人 Wait，否则句柄泄漏。
	go func() { _ = cmd.Wait() }()
	return nil
}

// shellExecuteOpen 是 ShellExecuteW("open") 兜底，返回值 <= 32 视为失败。
func shellExecuteOpen(rawURL string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(rawURL)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW 返回 %d（%v）", r, callErr)
	}
	return nil
}

// webView2ClientGUID 是 Edge Update 里 WebView2 Runtime 的固定产品 ID。
const webView2ClientGUID = "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

// webview2RuntimePath 判断 WebView2 Runtime 是否安装：
// 先查 Edge Update 的注册表项（三处，含 32 位视图），再退而扫安装目录。
// 返回空字符串表示没装。
func webview2RuntimePath() string {
	// 有些部署工具会把 Runtime 放在非标准目录，并设置这个变量。
	if dir := strings.TrimSpace(os.Getenv("WEBVIEW2_BROWSER_EXECUTABLE_FOLDER")); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "msedgewebview2.exe")); err == nil {
			return "env:" + dir
		}
	}

	var unverifiedPV string
	keys := []struct {
		root registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\` + webView2ClientGUID},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webView2ClientGUID},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webView2ClientGUID},
	}
	for _, k := range keys {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		pv, _, errPV := key.GetStringValue("pv")
		loc, _, _ := key.GetStringValue("location")
		_ = key.Close()
		if errPV != nil || strings.TrimSpace(pv) == "" || pv == "0.0.0.0" {
			continue
		}
		if strings.TrimSpace(loc) != "" {
			if _, err := os.Stat(filepath.Join(loc, "msedgewebview2.exe")); err == nil {
				return pv
			}
			continue
		}
		// location 为空：注册表有记录但确认不了文件在哪，先记下版本号，
		// 交给下面的目录扫描去验证（避免"注册表说装了、其实文件没了"）。
		if unverifiedPV == "" {
			unverifiedPV = pv
		}
	}

	// 注册表被清理过但文件还在的情况：扫标准安装目录。
	roots := []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		base := filepath.Join(root, "Microsoft", "EdgeWebView", "Application")
		matches, err := filepath.Glob(filepath.Join(base, "*", "msedgewebview2.exe"))
		if err != nil || len(matches) == 0 {
			continue
		}
		if len(matches) > 0 {
			return "file:" + matches[0]
		}
	}
	return unverifiedPV
}
