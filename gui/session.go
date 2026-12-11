// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/storage/keygen"
	"github.com/iyear/tdl/core/util/netcheck"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/tclient"
)

// UserInfo 是 /api/state 里的登录用户信息。
type UserInfo struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"firstName"`
	Phone     string `json:"phone"`
}

var (
	// errNotLoggedIn 表示当前没有可用的 Telegram 会话。
	errNotLoggedIn = errors.New("未登录，请先登录 Telegram 账号")
	// errUnauthorized 表示本地会话已被 Telegram 判定失效。
	errUnauthorized = errors.New("本地会话已失效，请重新登录")
	// errDegraded 表示本地会话还在、只是连接暂时断了（正在重连）。
	// 各个 handler 把 Client() 的错误一律写 401，所以这里只能靠文案区分：
	// 网络抖动时不能让用户看到「未登录，请先登录」而把界面退回登录页。
	errDegraded = errors.New("连接中断，正在重连")
)

// session 持有长生命周期的 Telegram 客户端。
//
// gotd 的 client 不能并发 Run，所以「建立/保持连接」固定在一个 goroutine 里
// （loop），/api/state 之类的请求只读加锁后的缓存状态，永远不会阻塞在网络上。
// 请求侧的 API 调用（下载、上传、会话列表）可以并发使用 Client()。
type session struct {
	base     context.Context
	root     kv.Storage
	log      *zap.Logger
	onChange func()
	// onSessionChange 是会话身份变化（登录/注销/换 namespace/断连）的第二个回调。
	// App 在 gui.go 里把它设为 sessionChanged：那里清对话列表缓存和头像负缓存，
	// 避免上一个账号的列表继续以 cached:true 展示。
	onSessionChange func()

	mu        sync.RWMutex
	kvd       storage.Storage
	ns        string
	proxy     string
	ntp       string
	reconnect time.Duration

	client   *telegram.Client
	peersMgr *peers.Manager

	user       *UserInfo
	loggedIn   bool
	connecting bool
	hasSession bool
	lastErr    string
	// degraded 为 true 表示「会话还在，只是连接暂时不可用」：
	// 传输错误（预检失败、网络抖动、FLOOD_WAIT）只置它，不清登录态。
	degraded bool

	// lastIdentity 是上一次 emit() 时的会话身份摘要。身份真的变了才调
	// onSessionChange（见 emit）：emit 每次状态变化都会走，不能每次都清缓存，
	// 否则一次重连风暴会把 120s 的对话列表缓存反复打掉。
	lastIdentity string

	runCancel  context.CancelFunc
	runDone    chan struct{}
	running    bool
	generation int64
}

// sessionSnapshot 是 /api/state 需要的会话状态快照。
type sessionSnapshot struct {
	LoggedIn   bool
	Connecting bool
	HasSession bool
	User       *UserInfo
	Error      string
	// Degraded 为 true 表示登录态还在、只是连接中断正在重连。
	// 前端据此显示「连接中断，正在重连」而不是退回登录页。
	Degraded bool
}

func newSession(base context.Context, root kv.Storage, cfg Config) (*session, error) {
	s := &session{
		base:      base,
		root:      root,
		log:       logctx.From(base).Named("session"),
		proxy:     cfg.Proxy,
		ntp:       viper.GetString(consts.FlagNTP),
		reconnect: 5 * time.Minute,
		ns:        cfg.Namespace,
	}

	kvd, err := root.Open(cfg.Namespace)
	if err != nil {
		return nil, fmt.Errorf("打开会话存储失败（namespace=%s）: %w", cfg.Namespace, err)
	}
	s.kvd = kvd

	return s, nil
}

// Snapshot 返回当前状态，调用方拿到的是拷贝。
func (s *session) Snapshot() sessionSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := sessionSnapshot{
		LoggedIn:   s.loggedIn,
		Connecting: s.connecting,
		HasSession: s.hasSession,
		Error:      s.lastErr,
		Degraded:   s.degraded,
	}
	if s.user != nil {
		u := *s.user
		snap.User = &u
	}
	return snap
}

// Client 返回可以并发调用的 Telegram 客户端与会话存储。
func (s *session) Client() (*telegram.Client, storage.Storage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.degraded {
		// 登录态还在、只是连接断了正在重连：还是 401（调用方一律写 401），
		// 但文案是「连接中断，正在重连」，前端不会把用户退回登录页。
		// 已经拿到 client 的在飞请求不受影响：loop 退出时不再置空指针。
		return nil, nil, errDegraded
	}
	if !s.loggedIn || s.client == nil || s.kvd == nil {
		return nil, nil, errNotLoggedIn
	}
	return s.client, s.kvd, nil
}

// Peers 返回 Peer 管理器（仅在已登录时可用）。
func (s *session) Peers() (*peers.Manager, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.degraded {
		return nil, errDegraded
	}
	if s.peersMgr == nil {
		return nil, errNotLoggedIn
	}
	return s.peersMgr, nil
}

// Storage 返回会话存储（无论是否登录都能拿到）。
func (s *session) Storage() storage.Storage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.kvd
}

// Start 检测本地会话并启动连接循环。没有会话时立即返回，不碰网络。
func (s *session) Start() {
	has := s.detectSession()
	s.mu.Lock()
	s.hasSession = has
	if !has {
		s.loggedIn = false
		s.connecting = false
		s.user = nil
	}
	s.mu.Unlock()
	s.emit()

	if has {
		s.connect()
	}
}

// Restart 断开当前连接并按最新配置重连（登录成功后、改代理/namespace 后调用）。
func (s *session) Restart() {
	s.stop()
	s.Start()
}

// Reconfigure 应用新的代理/namespace 配置后重连。
func (s *session) Reconfigure(cfg Config) {
	s.mu.Lock()
	nsChanged := s.ns != cfg.Namespace
	s.proxy = cfg.Proxy
	s.ns = cfg.Namespace
	s.mu.Unlock()

	if nsChanged {
		kvd, err := s.root.Open(cfg.Namespace)
		if err != nil {
			s.setError(fmt.Sprintf("切换 namespace 失败: %v", err))
			return
		}
		s.mu.Lock()
		s.kvd = kvd
		s.mu.Unlock()
	}

	s.Restart()
}

// stop 取消当前连接循环并等待它退出。
func (s *session) stop() {
	s.mu.Lock()
	cancel := s.runCancel
	done := s.runDone
	s.mu.Unlock()

	if cancel == nil {
		return
	}

	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			s.log.Warn("等待旧连接退出超时")
		}
	}
}

// detectSession 只看本地存储里有没有 session 数据，不联网。
func (s *session) detectSession() bool {
	kvd := s.Storage()
	if kvd == nil {
		return false
	}

	ctx, cancel := context.WithTimeout(s.base, 5*time.Second)
	defer cancel()

	b, err := storage.NewSession(kvd, false).LoadSession(ctx)
	if err != nil {
		s.log.Warn("读取本地会话失败", zap.Error(err))
		return false
	}
	return len(b) > 0
}

func (s *session) connect() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(s.base)
	done := make(chan struct{})
	s.runCancel = cancel
	s.runDone = done
	s.running = true
	s.connecting = true
	s.generation++
	gen := s.generation
	s.mu.Unlock()

	s.emit()
	go s.loop(ctx, done, gen)
}

// loop 是唯一的连接循环：预检 → 建客户端 → 保持连接 → 失败重试。
func (s *session) loop(ctx context.Context, done chan struct{}, gen int64) {
	defer close(done)
	defer func() {
		s.mu.Lock()
		if s.generation == gen {
			s.running = false
			s.connecting = false
			// 这里不能把 client/peersMgr 置空：loop 退出后正在跑的请求
			// （下载、列表、头像）还在用这个 client，置空会让它们在
			// 下一行代码上直接报 401/panic。保留指针，只置 degraded：
			// 新请求拿到 errDegraded，在飞请求继续用旧 client。
			if s.loggedIn && s.client != nil {
				s.degraded = true
			}
		}
		s.mu.Unlock()
		s.emit()
	}()

	backoff := 5 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}

		// 先用 6s 的 TCP 探测确认可达：否则 gotd 会在 Run 里按
		// reconnect-timeout（默认 5 分钟）静默重试，界面一直卡在「连接中」。
		if err := s.preflight(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.setError(fmt.Sprintf("无法连接 Telegram：%v", err))
			if !s.sleep(ctx, backoff) {
				return
			}
			continue
		}

		retry, err := s.runOnce(ctx, gen)
		if ctx.Err() != nil {
			return
		}

		if !retry {
			return
		}
		if err != nil {
			s.setError(fmt.Sprintf("连接中断：%v", err))
		}
		if !s.sleep(ctx, backoff) {
			return
		}
	}
}

func (s *session) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *session) preflight(ctx context.Context) error {
	dial, err := netcheck.Dialer(s.proxyString())
	if err != nil {
		return fmt.Errorf("代理配置不合法: %w", err)
	}

	results := netcheck.Probe(ctx, dial, 6*time.Second)
	if ok, _ := netcheck.Count(results); ok == 0 {
		return fmt.Errorf("所有 Telegram 数据中心都不可达（%s）", netcheck.ShortErr(netcheck.FirstFailure(results)))
	}
	return nil
}

func (s *session) proxyString() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.proxy
}

// runOnce 建客户端并保持连接，直到连接断开或 ctx 取消。
// 返回 retry=false 表示「本地会话失效」，需要用户重新登录，不该继续重试。
func (s *session) runOnce(ctx context.Context, gen int64) (retry bool, err error) {
	s.mu.RLock()
	proxy, ntp, kvd, reconnect := s.proxy, s.ntp, s.kvd, s.reconnect
	s.mu.RUnlock()

	c, err := tclient.New(ctx, tclient.Options{
		KV:               kvd,
		Proxy:            proxy,
		NTP:              ntp,
		ReconnectTimeout: reconnect,
		UpdateHandler:    nil,
	}, false)
	if err != nil {
		return true, fmt.Errorf("创建客户端失败: %w", err)
	}

	runErr := c.Run(ctx, func(runCtx context.Context) error {
		statusCtx, cancel := context.WithTimeout(runCtx, 20*time.Second)
		status, err := c.Auth().Status(statusCtx)
		cancel()
		if err != nil {
			return err
		}
		if !status.Authorized {
			return errUnauthorized
		}

		selfCtx, cancel := context.WithTimeout(runCtx, 20*time.Second)
		self, err := c.Self(selfCtx)
		cancel()
		if err != nil {
			return err
		}

		s.setReady(c, &UserInfo{
			ID:        self.ID,
			Username:  self.Username,
			FirstName: self.FirstName,
			Phone:     self.Phone,
		}, gen)

		s.log.Info("已连接 Telegram", zap.Int64("user_id", self.ID))

		// 保持连接：gotd 的 Run 回调返回就会关掉客户端
		<-runCtx.Done()
		return nil
	})

	if errors.Is(runErr, errUnauthorized) {
		s.mu.Lock()
		s.loggedIn = false
		s.connecting = false
		s.user = nil
		s.degraded = false
		s.lastErr = errUnauthorized.Error()
		s.mu.Unlock()
		s.emit()
		return false, nil
	}

	if runErr == nil || errors.Is(runErr, context.Canceled) {
		return true, nil
	}
	return true, runErr
}

func (s *session) setReady(c *telegram.Client, user *UserInfo, gen int64) {
	s.mu.Lock()
	if s.generation != gen {
		s.mu.Unlock()
		return
	}
	s.client = c
	s.peersMgr = peers.Options{Storage: storage.NewPeers(s.kvd)}.Build(c.API())
	s.user = user
	s.loggedIn = true
	s.connecting = false
	s.hasSession = true
	s.lastErr = ""
	s.degraded = false
	s.mu.Unlock()

	s.emit()
}

// setError 记录一次「连接暂时不可用」。
//
// 以前这里顺手把 loggedIn/user 清掉，于是预检失败（所有 DC 不可达）这种
// 纯网络问题会让 /api/state 报 loggedIn:false，界面直接把用户退回登录页。
// 现在只有 errUnauthorized（runOnce 里判定本地会话已失效）才有权清登录态；
// 传输错误只记 lastErr + 置 degraded。
func (s *session) setError(msg string) {
	s.mu.Lock()
	s.lastErr = msg
	// 登录态和 user 一个字都不动：只有 errUnauthorized 能清它们。
	// 这里只置 degraded —— 有会话但连不上，界面显示「连接中断，正在重连」。
	// 没有本地会话时（从没登录过）连 degraded 都不该置，否则「未登录」会被盖成「重连中」。
	if s.hasSession {
		s.degraded = true
	}
	s.mu.Unlock()

	s.log.Warn("会话不可用", zap.String("error", msg))
	s.emit()
}

// Logout 注销当前账号：先尽力通知服务端，再清本地会话并断开连接。
func (s *session) Logout(ctx context.Context) error {
	s.mu.RLock()
	c := s.client
	kvd := s.kvd
	s.mu.RUnlock()

	if c != nil {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if _, err := c.API().AuthLogOut(lctx); err != nil {
			s.log.Warn("通知服务端注销失败，仍会清除本地会话", zap.Error(err))
		}
		cancel()
	}

	s.stop()

	if kvd != nil {
		if err := kvd.Delete(context.Background(), keygen.New("session")); err != nil {
			return fmt.Errorf("清除本地会话失败: %w", err)
		}
	}

	s.mu.Lock()
	s.loggedIn = false
	s.connecting = false
	s.hasSession = false
	s.degraded = false
	s.user = nil
	s.client = nil
	s.peersMgr = nil
	s.lastErr = ""
	s.mu.Unlock()

	s.emit()
	return nil
}

func (s *session) emit() {
	if fn := s.onChange; fn != nil {
		fn()
	}

	// 第二个回调：会话身份变了（登录/注销/换 namespace/换账号）才清
	// 对话列表缓存和头像负缓存。判据是 namespace + hasSession + user ID，
	// 而不是「emit 被调了」：重连风暴里 emit 每几秒就走一次，
	// 每次都清缓存会把 120s 的对话列表缓存变成永远不命中。
	s.mu.Lock()
	id := fmt.Sprintf("%s|%v|%d", s.ns, s.hasSession, s.userIDLocked())
	changed := id != s.lastIdentity
	s.lastIdentity = id
	s.mu.Unlock()

	if changed {
		if fn := s.onSessionChange; fn != nil {
			fn()
		}
	}
}

// userIDLocked 返回当前登录用户的 ID（未登录为 0）。调用方必须已持 s.mu。
func (s *session) userIDLocked() int64 {
	if s.user == nil {
		return 0
	}
	return s.user.ID
}

// suspend 在登录流程开始前断开现有连接：同一份 session 不能被两个客户端同时跑。
func (s *session) suspend() {
	s.stop()

	s.mu.Lock()
	s.loggedIn = false
	s.connecting = false
	s.degraded = false
	s.client = nil
	s.peersMgr = nil
	s.mu.Unlock()

	s.emit()
}
