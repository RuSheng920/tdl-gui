// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/iyear/tdl/pkg/consts"
)

const (
	// cookieName 是鉴权 cookie 名。
	cookieName = "tdlgui"
	// maxBody 是请求体上限，避免前端误传大文件把内存吃光。
	maxBody = 4 << 20
)

// App 是所有 HTTP 接口共享的运行时状态。
type App struct {
	ctx     context.Context
	log     *zap.Logger
	dataDir string

	store *store
	sess  *session
	login *loginFlow
	tasks *taskManager
	chats chatCache
	media mediaState
	hub   *hub
	ring  *ring

	token      string
	port       atomic.Int32
	serverOnly bool

	// srv 是 HTTP 服务本体；/api/quit 要靠它停止接受新连接。
	srv *server

	// onSessionChange 在会话状态变化时调用（登录/掉线/登出/换 namespace）。
	// 用来清掉跟账号绑定的缓存：对话列表、头像负缓存。
	onSessionChange func()
}

// stateResp 是 GET /api/state 与 SSE state 事件的载荷。
type stateResp struct {
	Version    string    `json:"version"`
	LoggedIn   bool      `json:"loggedIn"`
	Connecting bool      `json:"connecting"`
	User       *UserInfo `json:"user"`
	Platform   string    `json:"platform"`
	DataDir    string    `json:"dataDir"`
	Config     Config    `json:"config"`
	// Error 是当前连接失败的原因，供界面直接显示（契约外的补充字段）。
	Error string `json:"error,omitempty"`
	// Degraded 为 true 表示本地会话还在、只是连接暂时断了（正在重连）。
	// 界面据此显示「连接中断，正在重连」而不是把人踢回登录页。
	Degraded bool `json:"degraded,omitempty"`
	// BrowserMode 为 true 表示这次没开出独立窗口，界面跑在浏览器里；
	// BrowserReason 是原因（没有 WebView2 运行时 / 初始化超时 等）。
	BrowserMode   bool   `json:"browserMode,omitempty"`
	BrowserReason string `json:"browserReason,omitempty"`
	// DataDirError 非空表示数据目录是降级出来的（HOME 读不到、目标只读等）；
	// 界面顶部应该直接告诉用户「数据没有落在你期望的位置」。
	DataDirError string `json:"dataDirError,omitempty"`
	// Portable 为 true 表示当前是绿色版（数据目录由 TDL_DATA_DIR 或
	// exe 旁边的 portable.txt 指定），不会往 %LOCALAPPDATA% 写任何东西。
	Portable bool `json:"portable,omitempty"`
}

// routes 组装全部路由。
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/health", a.handleHealth)
	mux.HandleFunc("/api/state", a.handleState)
	mux.HandleFunc("/api/events", a.handleEvents)
	mux.HandleFunc("/api/config", a.handleConfig)
	mux.HandleFunc("/api/logs", a.handleLogs)
	mux.HandleFunc("/api/fs", a.handleFS)
	mux.HandleFunc("/api/open", a.handleOpen)
	mux.HandleFunc("/api/doctor", a.handleDoctor)
	mux.HandleFunc("/api/quit", a.handleQuit)

	mux.HandleFunc("/api/login/qr", a.handleLoginQR)
	mux.HandleFunc("/api/login/qr/password", a.handleLoginQRPassword)
	mux.HandleFunc("/api/login/code", a.handleLoginCode)
	mux.HandleFunc("/api/login/code/verify", a.handleLoginCodeVerify)
	mux.HandleFunc("/api/login/desktop", a.handleLoginDesktop)
	mux.HandleFunc("/api/login/logout", a.handleLogout)

	mux.HandleFunc("/api/chats", a.handleChats)
	mux.HandleFunc("/api/messages", a.handleChatMessages)
	mux.HandleFunc("/api/chats/export", a.handleChatsExport)

	mux.HandleFunc("/api/tasks", a.handleTasks)
	mux.HandleFunc("/api/tasks/", a.handleTaskAction)

	mux.HandleFunc("/api/download", a.handleDownload)
	mux.HandleFunc("/api/upload", a.handleUpload)

	// 界面用的图：会话头像、消息缩略图、本地图片缩略图、本地视频原始字节（支持 Range）
	mux.HandleFunc("/api/avatar", a.handleAvatar)
	mux.HandleFunc("/api/msgthumb", a.handleMsgThumb)
	// /api/thumb 与 /api/raw 按前端给的路径读本地文件，必须先过 allowedPath：
	// 路径不在下载目录 / 数据目录 / 已有任务目录之内就 403（见 gui/fs.go）。
	mux.HandleFunc("/api/thumb", a.guardLocalPath(a.handleLocalThumb))
	mux.HandleFunc("/api/raw", a.guardLocalPath(a.handleLocalRaw))

	mux.HandleFunc("/", a.handleStatic)

	return a.auth(mux)
}

// auth 做 token 鉴权：?k=<token> 换 cookie 后 302，其它请求靠 cookie。
func (a *App) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 健康检查始终放行，便于启动探活
		if r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}

		if k := r.URL.Query().Get("k"); k != "" {
			if subtle.ConstantTimeCompare([]byte(k), []byte(a.token)) == 1 {
				http.SetCookie(w, &http.Cookie{
					Name:     cookieName,
					Value:    a.token,
					Path:     "/",
					HttpOnly: true,
					SameSite: http.SameSiteStrictMode,
				})

				// 去掉 k 参数再跳转，避免 token 留在地址栏/历史里
				q := r.URL.Query()
				q.Del("k")
				target := r.URL.Path
				if len(q) > 0 {
					target += "?" + q.Encode()
				}
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
		}

		if a.authorized(r) {
			next.ServeHTTP(w, r)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "unauthorized：请从桌面快捷方式或带 ?k=<token> 的地址打开")
	})
}

func (a *App) authorized(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.token)) == 1
}

func (a *App) version() string {
	if consts.Version == "" {
		return "dev"
	}
	return consts.Version
}

// state 组装 /api/state 的响应（不联网、不加锁等待超过一次 RWMutex）。
func (a *App) state() stateResp {
	snap := a.sess.Snapshot()
	reason, _, browserMode := BrowserFallback()
	return stateResp{
		Version:       a.version(),
		LoggedIn:      snap.LoggedIn,
		Connecting:    snap.Connecting,
		User:          snap.User,
		Platform:      runtime.GOOS,
		DataDir:       a.dataDir,
		Config:        a.store.get(),
		Error:         snap.Error,
		BrowserMode:   browserMode,
		BrowserReason: reason,
		DataDirError:  consts.DataDirError,
		Portable:      consts.Portable,
		Degraded:      snap.Degraded,
	}
}

// emitState 把最新状态推给所有 SSE 连接。
func (a *App) emitState() {
	a.hub.broadcast("state", a.state())
}

// sessionChanged 是 onSessionChange 的实现：会话身份变了就把跟账号绑定的缓存清掉。
//
// 放在这里是因为 App 的结构体和装配都在本文件，缓存本身在别的文件里。
func (a *App) sessionChanged() {
	a.chats.invalidate()
	a.media.reset()
	if a.onSessionChange != nil {
		a.onSessionChange()
	}
}

func (a *App) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": a.version(),
		"port":    a.port.Load(),
	})
}

// handleQuit 处理 POST /api/quit：让整个进程优雅退出。
//
// 这是 windowsgui 构建里唯一的退出入口——那个构建没有控制台，用户按不到 Ctrl+C，
// 没有托盘图标，以前只能去任务管理器杀进程。
//
// 必须先把 200 写回去再触发退出：窗口一关，进程随时可能结束，
// 响应还没发出去前端就只看到连接断开，会误以为「退出失败」。
// 所以这里同步写响应 + Flush，然后在一个 goroutine 里稍等一下再 RequestQuit。
func (a *App) handleQuit(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	logf("界面请求退出（%s）", r.URL.Path)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	go func() {
		// 给 TCP 一点时间把 200 送到浏览器；本地回环上 150ms 绰绰有余。
		time.Sleep(150 * time.Millisecond)
		a.shutdown("界面请求退出")
	}()
}

// shutdown 触发进程退出并让 HTTP 服务停止接受新连接。
//
// RunWindow / runInBrowser 收到 quit channel 后会正常返回，Run 随之结束；
// 这里额外关掉 listener，是为了不让「已经点了退出」的实例继续接受新请求
// （否则第二个实例会认为它还活着，又把界面指向一个正在关闭的进程）。
func (a *App) shutdown(reason string) {
	RequestQuit(reason)

	if a.srv != nil {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.srv.Shutdown(sctx)
	}
}

func (a *App) handleState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, a.state())
}

// handleEvents 是 SSE 长连接：先补一条 state 快照，之后按事件推送。
func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "当前连接不支持 SSE")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if _, err := io.WriteString(w, "retry: 3000\n\n"); err != nil {
		return
	}
	flusher.Flush()

	c := a.hub.subscribe()
	defer a.hub.unsubscribe(c)

	// 立刻给一份完整状态，前端不用再单独请求 /api/state
	if err := writeSSEEvent(w, "state", a.state()); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-c.ch:
			if !open {
				return
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			// 心跳：注释行，浏览器不会当作事件
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w io.Writer, name string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
	return err
}

// setViper 把配置同步到 viper：dl/up 内部仍从 viper 读线程数、并发数等。
func (a *App) setViper(cfg Config) {
	viper.Set(consts.FlagProxy, cfg.Proxy)
	viper.Set(consts.FlagNamespace, cfg.Namespace)
	viper.Set(consts.FlagThreads, cfg.Threads)
	viper.Set(consts.FlagLimit, cfg.Limit)
	viper.Set(consts.FlagPoolSize, cfg.PoolSize)
	viper.Set(consts.FlagDlTemplate, cfg.Template)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	if err := dec.Decode(v); err != nil {
		if err == io.EOF {
			return fmt.Errorf("请求体不能为空")
		}
		return fmt.Errorf("请求体解析失败: %v", err)
	}
	return nil
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return false
	}
	return true
}

// server 包一层 http.Server，负责监听与优雅退出。
type server struct {
	ln   net.Listener
	srv  *http.Server
	port int
}

// Shutdown 停止接受新连接并让在途请求收尾。
func (s *server) Shutdown(ctx context.Context) error {
	if s == nil || s.srv == nil {
		return nil
	}
	return s.srv.Shutdown(ctx)
}

// listen 监听回环地址；端口被占用时重试 10 次（0 表示随机端口）。
func listen(port int) (net.Listener, error) {
	var lastErr error
	for i := 0; i < 10; i++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return ln, nil
		}
		lastErr = err
		time.Sleep(200 * time.Millisecond)
	}
	return nil, fmt.Errorf("监听 127.0.0.1:%d 失败（重试 10 次）: %w", port, lastErr)
}

// startServer 启动 HTTP 服务，返回实际端口。
func startServer(ctx context.Context, app *App, port int) (*server, error) {
	ln, err := listen(port)
	if err != nil {
		return nil, err
	}

	actual := ln.Addr().(*net.TCPAddr).Port
	app.port.Store(int32(actual))

	s := &server{
		ln:   ln,
		port: actual,
		srv: &http.Server{
			Handler:           app.routes(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			// SSE 是长连接，不能设 WriteTimeout
		},
	}
	app.srv = s

	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(sctx)
	}()

	go func() {
		if err := s.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			app.log.Error("HTTP 服务异常退出", zap.Error(err))
		}
	}()

	return s, nil
}

// writePortFile 把实际端口写到 <dataDir>/gui-port.txt（--server 模式）。
func writePortFile(dataDir string, port int) error {
	path := filepath.Join(dataDir, "gui-port.txt")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(fmt.Sprintf("%d\n", port)), 0o600)
}
