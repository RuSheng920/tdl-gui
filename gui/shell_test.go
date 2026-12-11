// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
)

// TestQuitEndpointRequiresPost /api/quit 只认 POST。
func TestQuitEndpointRequiresPost(t *testing.T) {
	a := &App{log: zap.NewNop(), hub: newHub(), token: "t"}

	req := httptest.NewRequest(http.MethodGet, "/api/quit", nil)
	rec := httptest.NewRecorder()
	a.handleQuit(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/quit 应返回 405，得到 %d", rec.Code)
	}
}

// TestQuitEndpointRequiresToken /api/quit 必须和其他 /api/* 一样过 token 鉴权
// （只有 /api/health 豁免）。
func TestQuitEndpointRequiresToken(t *testing.T) {
	a := &App{log: zap.NewNop(), hub: newHub(), token: "secret-token"}
	h := a.routes()

	// 不带任何凭据
	req := httptest.NewRequest(http.MethodPost, "/api/quit", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("不带 token 应返回 401，得到 %d", rec.Code)
	}

	// 带 cookie
	req = httptest.NewRequest(http.MethodPost, "/api/quit", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: "secret-token"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("带正确 token 应返回 200，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "{\"ok\":true}\n" {
		t.Fatalf("响应体应为 {\"ok\":true}，得到 %q", rec.Body.String())
	}

	// 顺带确认 /api/health 仍然豁免鉴权。
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/health 必须免鉴权，得到 %d", rec.Code)
	}
}

// TestRequestQuitUnblocksWaitForShutdown /api/quit 必须能让浏览器模式的
// waitForShutdown 正常返回（否则进程只能被任务管理器杀掉）。
func TestRequestQuitUnblocksWaitForShutdown(t *testing.T) {
	// quitCh 是进程级单例，这里只测「收到退出后 waitForShutdown 会返回」，
	// 所以自己起一个 select 等它，而不是真去动全局 channel。
	done := make(chan struct{})
	go func() {
		waitForShutdown()
		close(done)
	}()

	// 给 waitForShutdown 一点时间注册 signal.Notify
	time.Sleep(50 * time.Millisecond)
	RequestQuit("测试")

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RequestQuit 之后 waitForShutdown 应该在 3 秒内返回")
	}
}

// TestRequestQuitIsIdempotent 重复调用（点两次退出、同时收到信号）不能 panic。
func TestRequestQuitIsIdempotent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			RequestQuit("并发调用")
		}()
	}
	wg.Wait()
	// 再调一次确认不会 panic（close 已关闭的 channel 会 panic）。
	RequestQuit("再来一次")
}

// TestRunningModeTracking 运行模式要能被记下与读出（写锁与 /api/state 都要用）。
func TestRunningModeTracking(t *testing.T) {
	old := RunningMode()
	t.Cleanup(func() { noteRunningMode(old) })

	noteRunningMode(modeWindow)
	if got := RunningMode(); got != modeWindow {
		t.Fatalf("应为 %q，得到 %q", modeWindow, got)
	}
	noteRunningMode(modeBrowser)
	if got := RunningMode(); got != modeBrowser {
		t.Fatalf("应为 %q，得到 %q", modeBrowser, got)
	}
}

// TestStateRespHasNewFields /api/state 要带上 dataDirError / portable / browserMode / browserReason。
func TestStateRespHasNewFields(t *testing.T) {
	a := &App{
		log:     zap.NewNop(),
		dataDir: t.TempDir(),
		hub:     newHub(),
		token:   "t",
		sess:    &session{},
	}
	a.store = &store{cfg: defaultConfig()}

	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	a.handleState(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("应返回 200，得到 %d", rec.Code)
	}

	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是合法 JSON：%v", err)
	}
	// browserMode / browserReason 是 omitempty：窗口模式下不出现，
	// 所以这里只断言「有 DataDir 字段」，其余字段由专门的浏览器模式测试覆盖。
	if _, ok := m["dataDir"]; !ok {
		t.Fatalf("/api/state 缺 dataDir：%s", rec.Body.String())
	}
}

// TestBrowserFallbackReportedInState 浏览器模式时 /api/state 要给出原因。
func TestBrowserFallbackReportedInState(t *testing.T) {
	noteBrowserFallback("没有检测到 Microsoft Edge WebView2 Runtime")

	a := &App{
		log:     zap.NewNop(),
		dataDir: t.TempDir(),
		hub:     newHub(),
		token:   "t",
		sess:    &session{},
	}
	a.store = &store{cfg: defaultConfig()}

	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	a.handleState(rec, req)

	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是合法 JSON：%v", err)
	}
	if m["browserMode"] != true {
		t.Fatalf("browserMode 应为 true：%s", rec.Body.String())
	}
	if got, _ := m["browserReason"].(string); got == "" {
		t.Fatalf("browserReason 应有值：%s", rec.Body.String())
	}
}
