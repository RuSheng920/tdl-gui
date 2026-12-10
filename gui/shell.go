// Package gui 是 tdl GUI 的 Web 前端 + 窗口外壳。
//
// 本文件（shell.go）只放平台无关的窗口契约：RunWindow 是后端唯一需要调用的入口，
// 真正的窗口实现由 shell_windows.go（WebView2）和 shell_other.go（系统浏览器）提供。
//
// 设计要点：
//   - 窗口初始化失败（Win7/Win10 没装 WebView2 Runtime、wine 里）不能让进程崩掉，
//     而是退回系统默认浏览器，并把原因写进 <dataDir>/gui.log。
//   - 退回浏览器后进程必须继续活着，否则 127.0.0.1 上的回环 HTTP 服务会跟着退出，
//     浏览器里的页面立刻打不开；所以这条路径会一直阻塞到进程收到退出信号为止。
package gui

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iyear/tdl/pkg/consts"
)

const (
	// DefaultTitle 是窗口标题。
	DefaultTitle = "tdl · Telegram 下载器"

	// DefaultWidth/DefaultHeight 是默认窗口尺寸（逻辑像素，DPI 感知后由 Windows 缩放）。
	DefaultWidth  = 1280
	DefaultHeight = 820

	// MinWidth/MinHeight 是窗口能被缩放到的最小尺寸。
	MinWidth  = 1024
	MinHeight = 680

	// BrowserModeEnv 设成 1/true/yes/on 时不起窗口，直接用系统默认浏览器打开。
	// 规范里写的是 TDl_GUI_BROWSER；Windows 环境变量不区分大小写，Linux 下
	// 额外认 TDL_GUI_BROWSER，免得手工敲的时候大小写踩坑。
	BrowserModeEnv     = "TDl_GUI_BROWSER"
	browserModeEnvAlt  = "TDL_GUI_BROWSER"
	browserModeEnvMode = "TDL_GUI_BROWSER_MODE"

	// LogFileName 是窗口壳的日志文件名，落在数据目录下。
	LogFileName = "gui.log"
)

// WindowOptions 描述主窗口。
type WindowOptions struct {
	Title  string // 空 = DefaultTitle
	Width  int    // 0 = DefaultWidth，小于 MinWidth 时按 MinWidth 算
	Height int    // 0 = DefaultHeight，小于 MinHeight 时按 MinHeight 算
	Debug  bool   // true 时打开 WebView2 开发者工具与右键菜单（仅 Windows）
	Force  bool   // true 时忽略「上次开窗口失败」的记录，强制再试窗口
	NoTray bool   // true 时不放托盘图标，点 × 直接退出（--no-tray / 设置里关掉托盘）
}

// 关闭询问只挂一次的原因：SetCloseHook 是进程级的窗口过程钩子，
// 而 runWindow 只会有一个窗口，所以用一个包级开关避免重复询问。
var (
	closeAskMu sync.Mutex
	// suppressCloseAsk 为 true 时点 × 不问直接退（用户已经从菜单/按钮选了「退出」）。
	suppressCloseAsk bool
)

// SuppressCloseAsk 让下一次关闭不再弹询问。
//
// 用途：用户主动点了界面上的「退出程序」或托盘菜单的「退出 tdl」，
// 这时再弹一次「要留在托盘吗」就是耍人。
func SuppressCloseAsk() {
	closeAskMu.Lock()
	suppressCloseAsk = true
	closeAskMu.Unlock()
}

func closeAskSuppressed() bool {
	closeAskMu.Lock()
	defer closeAskMu.Unlock()
	return suppressCloseAsk
}

// errWebViewUnavailable 表示"这台机器上开不了窗口，但进程还能用浏览器跑"。
// 平台实现返回它，RunWindow 据此决定要不要退回浏览器；其他错误直接向上抛。
var errWebViewUnavailable = errors.New("窗口不可用")

// 本次进程为什么没走独立窗口（浏览器模式）。
//
// 用途：用户双击后看到的是浏览器网页，第一反应是「为什么不是独立窗口」。
// 把原因通过 /api/state 暴露给界面，页面顶部就能直接说明白，不用去翻日志。
var (
	fallbackMu    sync.Mutex
	fallbackWhy   string
	fallbackSince time.Time
)

// noteBrowserFallback 记录进入浏览器模式的原因（只记第一次）。
func noteBrowserFallback(reason string) {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	if fallbackWhy != "" {
		return
	}
	fallbackWhy = reason
	fallbackSince = time.Now()
}

// BrowserFallback 返回浏览器模式的原因与进入时间；ok 为 false 表示当前是窗口模式。
func BrowserFallback() (reason string, since time.Time, ok bool) {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	if fallbackWhy == "" {
		return "", time.Time{}, false
	}
	return fallbackWhy, fallbackSince, true
}

// withDefaults 补齐零值并夹到最小尺寸，保证调用方传什么都不会出现 0×0 的窗口。
func (o WindowOptions) withDefaults() WindowOptions {
	if strings.TrimSpace(o.Title) == "" {
		o.Title = DefaultTitle
	}
	if o.Width == 0 {
		o.Width = DefaultWidth
	}
	if o.Height == 0 {
		o.Height = DefaultHeight
	}
	if o.Width < MinWidth {
		o.Width = MinWidth
	}
	if o.Height < MinHeight {
		o.Height = MinHeight
	}
	return o
}

// RunWindow 打开窗口并加载 url，阻塞到窗口关闭（或进程收到退出信号）。
//
// 后端只需要调这一个函数。返回 nil 表示窗口/浏览器都正常跑完；返回非 nil 时
// 后端可以据此决定退出码。WebView2 装不上时会自动退回默认浏览器，此时本函数
// 同样阻塞，直到用户关掉进程，而不是让服务提前退出。
func RunWindow(rawURL string, opt WindowOptions) error {
	opt = opt.withDefaults()

	if forced := browserModeForced(); forced != "" {
		logf("%s 生效，跳过窗口，直接用系统浏览器打开", forced)
		noteBrowserFallback("环境变量 " + forced + " 指定了浏览器模式")
		noteRunningMode(modeBrowser)
		return runInBrowser(rawURL)
	}

	err := runWindow(rawURL, opt)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errWebViewUnavailable):
		// 以前这里会「悄悄改用系统浏览器」——用户双击后看到的是一个浏览器标签页，
		// 第一反应就是「这不是独立窗口」。既然产品定位是原生窗口，窗口开不出来
		// 就必须明确报错并给出修复办法，而不是换一种界面糊弄过去。
		// 想用浏览器的人有明确开关：--browser 或 TDL_GUI_BROWSER=1。
		reason := strings.TrimPrefix(err.Error(), errWebViewUnavailable.Error()+"：")
		// 不调用 noteBrowserFallback：进程马上就要带着错误退出，界面根本不会打开，
		// 把它标成「浏览器模式」只会让日志和 /api/state 自相矛盾。
		logf("窗口无法创建：%s（不再退回浏览器，改为报错）", reason)
		return fmt.Errorf("%s\n\n%s", reason, webviewFixHint)
	default:
		return err
	}
}

// webviewFixHint 是窗口开不出来时给用户的修复指引。
//
// 这段文字会出现在原生错误对话框里，所以写成人话、给两条可操作的路。
const webviewFixHint = `tdl 需要 Microsoft Edge WebView2 Runtime 才能显示独立窗口。

修复办法（任选其一）：
  1. 安装 WebView2 Runtime（Win11 与新版 Win10 一般已自带）：
     https://go.microsoft.com/fwlink/p/?LinkId=2124703
  2. 如果你只想在浏览器里用，明确指定浏览器模式：
     tdl.exe gui --browser
     或设置环境变量 TDL_GUI_BROWSER=1`


// --- 运行模式（写进单实例锁，供第二个实例决定要不要激活窗口）----------------

const (
	// modeWindow 表示本实例开了原生窗口（WebView2）。
	modeWindow = "window"
	// modeBrowser 表示本实例只跑了回环服务，界面在系统浏览器里。
	modeBrowser = "browser"
)

var (
	runningModeMu sync.Mutex
	runningMode   string
)

// noteRunningMode 记下本进程最终以哪种方式展示界面。
//
// 窗口句柄要等 webview2.NewWithOptions 返回才有，而锁文件在它之前就写了，
// 所以先写「打算用窗口」，窗口真的建好后再由 runWindow 用真实 HWND 重写一次；
// 退回浏览器时同样重写一次，把 mode 改成 browser。
func noteRunningMode(mode string) {
	runningModeMu.Lock()
	runningMode = mode
	runningModeMu.Unlock()
}

// RunningMode 返回本进程当前的展示模式（空串表示还没决定）。
func RunningMode() string {
	runningModeMu.Lock()
	defer runningModeMu.Unlock()
	return runningMode
}

// --- 退出 ------------------------------------------------------------------

var (
	quitOnce sync.Once
	quitCh   = make(chan struct{})
)

// RequestQuit 触发进程内的优雅退出：窗口模式收到后关窗口，浏览器模式收到后
// 结束等待，RunWindow / runInBrowser 因此正常返回。
//
// 幂等：重复调用（包括 /api/quit 被点两次、同时又收到信号）只生效一次。
//
// 会顺便压制关闭询问：走到这里的都是「用户已经在界面上明确点了退出」，
// 再弹一次「要留在托盘吗」就是耍人。
func RequestQuit(reason string) {
	quitOnce.Do(func() {
		if reason == "" {
			reason = "未注明原因"
		}
		SuppressCloseAsk()
		logf("收到退出请求：%s", reason)
		close(quitCh)
	})
}

// quitting 返回退出 channel（只读），给等待方 select 用。
func quitting() <-chan struct{} { return quitCh }

// OpenInBrowser 用系统默认浏览器打开 url，是窗口方案不可用时的兜底。
//
// 只接受 http/https 且不含控制字符的 URL；实现不经过 shell，因此不会有命令注入。
func OpenInBrowser(rawURL string) error {
	if err := checkBrowserURL(rawURL); err != nil {
		return err
	}
	return openInBrowser(rawURL)
}

// runInBrowser 处理"没有窗口"的路径：开浏览器 → 记日志 → 阻塞到收到退出信号。
func runInBrowser(rawURL string) error {
	if err := OpenInBrowser(rawURL); err != nil {
		// 连浏览器都起不来：把完整 URL（含一次性 token）写进日志并带回错误，
		// 让用户能直接复制到浏览器里打开。
		logf("打开系统浏览器失败：%v；请手动在浏览器里访问 %s", err, rawURL)
		return fmt.Errorf("打开浏览器失败：%w\n\n请手动在浏览器里访问：\n%s", err, rawURL)
	}

	logf("已用系统默认浏览器打开 %s", redactURL(rawURL))
	logf("界面在浏览器里，关闭本进程（或按 Ctrl+C）后服务停止")
	waitForShutdown()
	return nil
}

// waitForShutdown 阻塞到进程收到中断/终止信号，或收到 /api/quit；没有窗口时靠它撑住回环服务。
//
// windowsgui 构建没有控制台，收不到 Ctrl+C，所以信号这条路只在命令行/管道里有用；
// 真正的退出入口是界面上的「退出」按钮（POST /api/quit → RequestQuit）。
// 这里不会自己乱退出，只会等这两类事件之一。
func waitForShutdown() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(ch)

	select {
	case sig := <-ch:
		if sig != nil {
			logf("收到退出信号 %v，退出浏览器模式", sig)
		}
	case <-quitting():
		logf("收到退出请求，退出浏览器模式")
	}
}

// browserModeForced 返回命中的环境变量名（空表示没有强制浏览器模式）。
func browserModeForced() string {
	for _, name := range []string{BrowserModeEnv, browserModeEnvAlt, browserModeEnvMode} {
		if truthy(os.Getenv(name)) {
			return name
		}
	}
	return ""
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on", "browser":
		return true
	}
	return false
}

// checkBrowserURL 只放行 http/https，并挡掉 CR/LF/NUL 之类的控制字符。
func checkBrowserURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("URL 为空")
	}
	if strings.ContainsAny(rawURL, "\r\n\x00") {
		return errors.New("URL 含控制字符，拒绝执行")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("URL 解析失败：%w", err)
	}
	switch u.Scheme {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("只允许 http/https URL，得到 %q", u.Scheme)
	}
}

// redactURL 去掉查询串里的 token，日志里不落凭据，只留 origin+path。
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u == nil {
		return "<无法解析的 URL>"
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// --- 日志 -------------------------------------------------------------------

var (
	logFileOnce sync.Once
	logFile     *os.File
)

// guiLogPath 解析日志路径：<dataDir>/gui.log。
//
// 数据目录的解析规则（TDL_DATA_DIR → exe 同目录的 portable.txt → %USERPROFILE%\.tdl）
// 统一在 pkg/consts 里做；这里只保留 TDL_GUI_LOG 作为日志文件本身的覆盖，
// 因为它要改的是「哪个文件」，而不是「哪个数据目录」。
func guiLogPath() string {
	if p := strings.TrimSpace(os.Getenv("TDL_GUI_LOG")); p != "" {
		return p
	}
	return filepath.Join(consts.DataDir, LogFileName)
}

// logFileHandle 打开（并缓存）gui.log，失败返回 nil。
func logFileHandle() *os.File {
	logFileOnce.Do(func() {
		path := guiLogPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		logFile = f
	})
	return logFile
}

// logf 往 gui.log 追加一行带时间戳的日志，任何失败都静默忽略（日志不能影响启动）。
func logf(format string, args ...any) {
	line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...)
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	// 有控制台时顺手打一份（windowsgui 构建下 stderr 无效，写入直接失败，无害）。
	_, _ = os.Stderr.WriteString("tdl gui: " + line)
	if f := logFileHandle(); f != nil {
		_, _ = f.WriteString(line)
	}
}
