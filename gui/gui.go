// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/spf13/viper"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/kv"
)

// Options 是 gui.Run 的启动参数，对应 `tdl gui` 的 flags。
type Options struct {
	// Port 是监听端口，0 表示随机。
	Port int
	// Server 为 true 时只跑 HTTP 服务，不打开窗口。
	Server bool
	// Browser 为 true 时强制用系统默认浏览器打开，不走窗口。
	Browser bool
	// Window 为 true 时强制尝试 WebView2 窗口（每次启动都会重试窗口，这个开关只多写一行日志）。
	Window bool
	// Open 为 true 时启动后自动打开界面（server/browser 模式下打开浏览器）。
	Open bool
	// Debug 为 true 时打开窗口的开发者工具，并让日志更啰嗦。
	Debug bool
	// NoTray 为 true 时不创建托盘图标，点窗口 × 直接退出。
	NoTray bool
	// Logger 是 cmd 在 PersistentPreRunE 里建好的 logger（带文件轮转）。
	Logger *zap.Logger
}

// dataDir 返回 GUI 的配置目录。
//
// 解析规则（TDL_DATA_DIR → exe 同目录的 portable.txt → %USERPROFILE%\.tdl）
// 统一在 pkg/consts 里做，GUI 不再自己读一遍环境变量：以前这里也认 TDL_DATA_DIR，
// 但登录态（bolt，cmd/root.go 走 consts.DataDir）不认，于是 gui.json / gui.lock /
// gui.log 搬走了、登录态还留在 %USERPROFILE%\.tdl，两边对不上。
func dataDir() string {
	return consts.DataDir
}

// Run 是 GUI 的总入口：起服务 → （可选）开窗口，阻塞到退出。
//
// 任何 panic 都会被兜住并弹对话框（windowsgui 构建没有控制台，否则等于无声退出）。
func Run(ctx context.Context, opts Options) (err error) {
	defer recoverToDialogs(&err)

	log := opts.Logger
	if log == nil {
		log = logctx.From(ctx)
	}

	root := kv.From(ctx)

	dir := dataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	// 第一行日志：双击后如果什么都没出现，至少能从这里看出进程到底跑到哪一步。
	logf("启动 tdl GUI %s：server=%v browser=%v port=%d 数据目录=%s", consts.Version, opts.Server, opts.Browser, opts.Port, dir)
	// 数据目录是降级出来的（HOME 读不到、目标目录只读等）时必须留痕：
	// 登录态、配置、日志全都跟着它走，悄悄换位置等于用户丢数据。
	if consts.DataDirError != "" {
		logf("数据目录降级：%s", consts.DataDirError)
		log.Warn("数据目录降级", zap.String("dataDir", dir), zap.String("reason", consts.DataDirError))
	}
	if consts.Portable {
		logf("便携模式：数据目录=%s（绿色版不写用户目录）", dir)
	}

	st, err := newStore(filepath.Join(dir, "gui.json"))
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}

	cfg := st.get()
	applyBaseViper(cfg)

	// 单实例：已经有实例在跑就直接把它打开
	lockPath := filepath.Join(dir, "gui.lock")
	existing, release, err := acquireInstanceLock(lockPath)
	if err != nil {
		return err
	}
	if existing == nil {
		defer func() {
			dropLockPath()
			release()
		}()
	}
	if existing != nil {
		url := fmt.Sprintf("http://127.0.0.1:%d/?k=%s", existing.Port, existing.Token)
		log.Info("已有实例在运行", zap.Int("port", existing.Port), zap.Int("pid", existing.PID), zap.String("mode", existing.Mode))

		// 已有实例是窗口模式时，激活那个窗口就够了：再开一个浏览器标签页
		// 只会让用户困惑（"为什么我双击了两次，出来的是网页"）。
		// 激活失败（句柄已死、旧锁文件没有 mode/hwnd）才退回开浏览器。
		if existing.Mode == modeWindow && activateExisting(existing) {
			log.Info("已激活现有窗口", zap.Uintptr("hwnd", existing.HWND))
			return nil
		}
		if err := OpenInBrowser(url); err != nil {
			log.Warn("打开现有实例失败", zap.Error(err))
			return fmt.Errorf("已有实例在运行（端口 %d），但无法自动打开：%v", existing.Port, err)
		}
		return nil
	}

	app := &App{
		ctx:        ctx,
		log:        log,
		dataDir:    dir,
		store:      st,
		hub:        newHub(),
		ring:       newRing(ringSize),
		token:      randomToken(),
		serverOnly: opts.Server,
	}
	app.login = newLoginFlow(app)
	app.tasks = newTaskManager(app)

	// 把 logger 复制一份进环形缓冲（给 /api/logs 和 SSE log 用）。
	// 只加一个 tee core，logutil 的文件轮转语义完全不动。
	core := newRingCore(app.ring, log.Core())
	app.log = log.WithOptions(zap.WrapCore(func(c zapcore.Core) zapcore.Core {
		return zapcore.NewTee(c, core)
	}))
	app.ring.onAppend = func(line LogLine) {
		app.hub.broadcast("log", line)
	}

	// 之后的日志都走带 tee 的 logger，并把 ctx 里的 logger 也换掉，
	// 这样 session/tasks 里的 logctx.From(ctx) 同样会进日志面板。
	log = app.log
	ctx = logctx.With(ctx, app.log)
	app.ctx = ctx

	sess, err := newSession(ctx, root, cfg)
	if err != nil {
		return err
	}
	sess.onChange = app.emitState
	// 会话身份变了（登录/注销/换 namespace）就清对话列表缓存和头像负缓存，
	// 否则换号后 120s 内还在用上一个账号的会话列表（cached:true）。
	sess.onSessionChange = app.sessionChanged
	app.sess = sess

	srv, err := startServer(ctx, app, opts.Port)
	if err != nil {
		return err
	}

	port := srv.port
	// 锁先写「打算用哪种方式展示界面」：窗口句柄要等 webview2 建好窗口才有，
	// 那时已经晚于写锁了。runWindow 会在窗口真的存在后回写真实 HWND，
	// 退回浏览器时回写 mode=browser（见 rewriteLockMode）。
	lock := lockInfo{
		PID:   os.Getpid(),
		Port:  port,
		Token: app.token,
		Mode:  modeBrowser,
	}
	if !opts.Server && !opts.Browser {
		lock.Mode = modeWindow
	}
	noteRunningMode(lock.Mode)
	setLockPath(lockPath)
	if err := writeLockInfo(lockPath, lock); err != nil {
		log.Warn("写单实例锁失败", zap.Error(err))
	}

	// 服务起来之后才连 Telegram：连不上也不能影响界面打开
	sess.Start()
	go app.tasks.pump(ctx)

	url := fmt.Sprintf("http://127.0.0.1:%d/?k=%s", port, app.token)
	log.Info("GUI 已启动", zap.String("url", redactURL(url)), zap.Bool("serverOnly", opts.Server))

	if opts.Server {
		// 契约：--server 无论如何都把实际端口写到 <dataDir>/gui-port.txt
		if err := writePortFile(dir, port); err != nil {
			log.Warn("写端口文件失败", zap.Error(err))
		}
		fmt.Printf("tdl GUI 服务已启动：http://127.0.0.1:%d/?k=%s\n", port, app.token)

		if opts.Open || opts.Browser {
			if err := OpenInBrowser(url); err != nil {
				log.Warn("打开浏览器失败", zap.Error(err))
			}
		}

		// --server 没有窗口也没有界面进程，退出入口只有信号和 /api/quit。
		waitForShutdown()
		return nil
	}

	if opts.Browser {
		if err := OpenInBrowser(url); err != nil {
			return fmt.Errorf("打开浏览器失败：%w", err)
		}
		log.Info("界面已在浏览器中打开，关闭进程即可退出")
		waitForShutdown()
		return nil
	}

	if opts.Open {
		// 窗口模式本来就会显示界面，--open 只影响"没有窗口"的路径
		log.Debug("窗口模式已包含打开界面，忽略 --open")
	}

	return RunWindow(url, WindowOptions{Title: DefaultTitle, Debug: opts.Debug, Force: opts.Window, NoTray: opts.NoTray})
}

// applyBaseViper 给 viper 填上 GUI 需要的默认值。
//
// GUI 没有走 cobra 的 flag 解析，viper 里这些键是空的；
// 而 dl/up 内部仍然从 viper 读线程数、并发数、连接池大小。
func applyBaseViper(cfg Config) {
	viper.Set(consts.FlagProxy, cfg.Proxy)
	viper.Set(consts.FlagNamespace, cfg.Namespace)
	viper.Set(consts.FlagThreads, cfg.Threads)
	viper.Set(consts.FlagLimit, cfg.Limit)
	viper.Set(consts.FlagPoolSize, cfg.PoolSize)
	viper.Set(consts.FlagDlTemplate, cfg.Template)

	// 这几个 GUI 不暴露，给 tdl 内部用一套安全的默认值
	if !viper.IsSet(consts.FlagDelay) {
		viper.Set(consts.FlagDelay, 0)
	}
	if !viper.IsSet(consts.FlagNTP) {
		viper.Set(consts.FlagNTP, "")
	}
	if !viper.IsSet(consts.FlagReconnectTimeout) {
		viper.Set(consts.FlagReconnectTimeout, 5*time.Minute)
	}
	if !viper.IsSet(consts.FlagDisableProgressPS) {
		viper.Set(consts.FlagDisableProgressPS, false)
	}
}

// randomToken 生成 32 位十六进制的一次性访问令牌。
func randomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// 极端情况下退化成时间戳，仍然只有本机能看到
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// lockInfo 是单实例锁文件的内容。
//
// 里面带 token 是为了"第二个实例能把已有界面直接打开"——
// 文件权限 0600，只有当前用户能读。
//
// Mode/HWND 是后加的字段：第二个实例据此决定「激活已有窗口」还是「开浏览器」。
// 老版本写的锁文件没有这两个字段，json 解出来是零值（mode=""、hwnd=0），
// 于是自然退回浏览器路径，不需要迁移。
type lockInfo struct {
	PID   int    `json:"pid"`
	Port  int    `json:"port"`
	Token string `json:"token"`
	// Mode 是已有实例的展示方式："window" / "browser"；空串表示老锁文件。
	Mode string `json:"mode,omitempty"`
	// HWND 是窗口模式下的原生窗口句柄；0 表示没有。
	HWND uintptr `json:"hwnd,omitempty"`
}

// acquireInstanceLock 尝试获取单实例锁。
//
// 返回 existing != nil 表示已经有实例在跑；release 只在本进程持有锁时非空。
func acquireInstanceLock(path string) (existing *lockInfo, release func(), err error) {
	for attempt := 0; attempt < 2; attempt++ {
		f, cerr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if cerr == nil {
			_ = f.Close()
			return nil, func() { _ = os.Remove(path) }, nil
		}
		if !os.IsExist(cerr) {
			return nil, nil, fmt.Errorf("创建单实例锁失败：%w", cerr)
		}

		// 锁已存在：等它被写入有效内容（上一个实例刚启动时会短暂为空）
		if info := readLock(path); info != nil && healthy(info.Port, info.Token) {
			return info, nil, nil
		}

		// 内容无效或进程已死：当作残留锁清掉后重试一次
		_ = os.Remove(path)
	}

	return nil, nil, fmt.Errorf("已有另一个 tdl GUI 实例在运行（%s）", path)
}

func readLock(path string) *lockInfo {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}

	var info lockInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil
	}
	if info.Port <= 0 || info.Token == "" {
		return nil
	}
	return &info
}

// writeLockInfo 把完整的锁信息写进锁文件。
func writeLockInfo(path string, info lockInfo) error {
	if info.PID == 0 {
		info.PID = os.Getpid()
	}
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// --- 锁文件的延迟回写 -------------------------------------------------------
//
// 窗口句柄要等 webview2.NewWithOptions 返回才知道，而锁文件在那之前就写了。
// 所以 Run 先写「打算用窗口」，窗口真的建好（或确定退回浏览器）后，
// 由 shell.go 调 rewriteLockMode 用真实 mode/HWND 覆盖一次。
// 读改写整个过程用一把锁串起来，避免和 release() 删除锁文件交错。

var (
	lockStateMu sync.Mutex
	lockPath    string
	lockLast    lockInfo
)

// setLockPath 记下本进程锁文件的位置，并缓存初始内容（之后回写要在它上面改）。
func setLockPath(path string) {
	lockStateMu.Lock()
	defer lockStateMu.Unlock()

	lockPath = path
	if info := readLock(path); info != nil {
		lockLast = *info
	}
}

// rewriteLockMode 用真实的展示方式与窗口句柄重写锁文件。
//
// 只在本进程已经持有锁（lockPath 非空）时生效；失败只记日志，
// 锁文件写坏了顶多是第二个实例退回开浏览器，不能影响主流程。
func rewriteLockMode(mode string, hwnd uintptr) {
	lockStateMu.Lock()
	defer lockStateMu.Unlock()

	if lockPath == "" {
		return
	}

	info := lockLast
	info.Mode = mode
	info.HWND = hwnd
	if info.PID == 0 {
		info.PID = os.Getpid()
	}
	if err := writeLockInfo(lockPath, info); err != nil {
		logf("回写单实例锁失败（mode=%s hwnd=%d）：%v", mode, hwnd, err)
		return
	}
	lockLast = info
}

// dropLockPath 清掉缓存的锁路径（进程要退出、锁文件即将被删）。
func dropLockPath() {
	lockStateMu.Lock()
	defer lockStateMu.Unlock()

	lockPath = ""
	lockLast = lockInfo{}
}

// healthy 探测某个端口上的实例是否还活着。
func healthy(port int, token string) bool {
	client := &http.Client{Timeout: 700 * time.Millisecond}

	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/health", port), nil)
	if err != nil {
		return false
	}
	req.AddCookie(&http.Cookie{Name: cookieName, Value: token})

	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode == http.StatusOK
}
