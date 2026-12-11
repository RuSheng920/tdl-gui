// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestLockRoundTrip 验证 writeLock/readLock 带着新字段往返一致。
func TestLockRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.lock")

	if err := writeLockInfo(path, lockInfo{
		PID:   1234,
		Port:  4321,
		Token: "deadbeef",
		Mode:  modeWindow,
		HWND:  0x1234abcd,
	}); err != nil {
		t.Fatalf("写锁失败：%v", err)
	}

	info := readLock(path)
	if info == nil {
		t.Fatal("读锁失败")
	}
	if info.PID != 1234 || info.Port != 4321 || info.Token != "deadbeef" {
		t.Fatalf("基础字段往返不一致：%+v", info)
	}
	if info.Mode != modeWindow {
		t.Fatalf("Mode 应为 %q，得到 %q", modeWindow, info.Mode)
	}
	if info.HWND != 0x1234abcd {
		t.Fatalf("HWND 应为 0x1234abcd，得到 %#x", info.HWND)
	}
}

// TestLockBrowserMode 浏览器模式的锁不带窗口句柄。
func TestLockBrowserMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.lock")

	if err := writeLockInfo(path, lockInfo{PID: 7, Port: 9, Token: "t", Mode: modeBrowser}); err != nil {
		t.Fatalf("写锁失败：%v", err)
	}

	info := readLock(path)
	if info == nil {
		t.Fatal("读锁失败")
	}
	if info.Mode != modeBrowser {
		t.Fatalf("Mode 应为 %q，得到 %q", modeBrowser, info.Mode)
	}
	if info.HWND != 0 {
		t.Fatalf("浏览器模式不该带 HWND，得到 %#x", info.HWND)
	}
}

// TestOldLockDegradesToBrowser 老版本写的锁没有 mode/hwnd：必须解得出来，
// 且 Mode 为空、HWND 为 0 —— Run 据此走浏览器路径，而不是当成「有窗口」。
func TestOldLockDegradesToBrowser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.lock")
	legacy := `{"pid":42,"port":8765,"token":"legacy-token"}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	info := readLock(path)
	if info == nil {
		t.Fatal("老格式锁必须能读出来")
	}
	if info.Port != 8765 || info.Token != "legacy-token" {
		t.Fatalf("老字段丢了：%+v", info)
	}
	if info.Mode != "" {
		t.Fatalf("老锁的 Mode 应为空串，得到 %q", info.Mode)
	}
	if info.HWND != 0 {
		t.Fatalf("老锁的 HWND 应为 0，得到 %#x", info.HWND)
	}
	// 关键行为：老锁不能被当成窗口模式去激活。
	if info.Mode == modeWindow {
		t.Fatal("老锁不能被识别成窗口模式")
	}
}

// TestLockRejectsGarbage 损坏/不完整的锁必须读成 nil，交给 acquireInstanceLock 当残留锁清掉。
func TestLockRejectsGarbage(t *testing.T) {
	dir := t.TempDir()

	cases := map[string]string{
		"空文件":     "",
		"不是 JSON": "not json at all",
		"缺 port":  `{"pid":1,"token":"x"}`,
		"缺 token": `{"pid":1,"port":2}`,
		"port 非正": `{"pid":1,"port":0,"token":"x"}`,
		"数组而不是对象": `[1,2,3]`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, "gui.lock")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readLock(path); got != nil {
			t.Fatalf("%s 应读成 nil，得到 %+v", name, got)
		}
	}

	if got := readLock(filepath.Join(dir, "不存在.lock")); got != nil {
		t.Fatalf("不存在的锁应读成 nil，得到 %+v", got)
	}
}

// TestDeadHWNFallsBackToBrowser 锁里的 HWND 指向一个已经死掉的窗口时，
// activateExisting 必须返回 false，让第二个实例退回开浏览器。
func TestDeadHWNFallsBackToBrowser(t *testing.T) {
	// 0 不可能是有效窗口句柄；再挑一个很大、几乎不可能被占用的值。
	for _, hwnd := range []uintptr{0, 0x7fff0001} {
		info := &lockInfo{PID: os.Getpid(), Port: 1, Token: "t", Mode: modeWindow, HWND: hwnd}
		if activateExisting(info) {
			t.Fatalf("HWND=%#x 不是活窗口，activateExisting 不该返回 true", hwnd)
		}
	}

	// 模式不是 window 的锁，就算带着 HWND 也不该去激活。
	browser := &lockInfo{PID: os.Getpid(), Port: 1, Token: "t", Mode: modeBrowser, HWND: 0x1234}
	if activateExisting(browser) {
		t.Fatal("浏览器模式不该尝试激活窗口")
	}
}

// TestRewriteLockMode 验证「先写打算用的模式，窗口建好后再回写真实 HWND」这条链路。
func TestRewriteLockMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.lock")

	// Run 先写：打算用窗口，但没有句柄。
	if err := writeLockInfo(path, lockInfo{PID: 99, Port: 8080, Token: "tok", Mode: modeWindow}); err != nil {
		t.Fatal(err)
	}
	setLockPath(path)
	t.Cleanup(dropLockPath)

	// runWindow 拿到句柄后回写。
	rewriteLockMode(modeWindow, 0xabc)

	info := readLock(path)
	if info == nil {
		t.Fatal("回写后锁读不出来")
	}
	if info.Mode != modeWindow || info.HWND != 0xabc {
		t.Fatalf("回写没有生效：%+v", info)
	}
	if info.Port != 8080 || info.Token != "tok" || info.PID != 99 {
		t.Fatalf("回写不该丢掉原有字段：%+v", info)
	}

	// 窗口关掉后清空句柄。
	rewriteLockMode(modeWindow, 0)
	if got := readLock(path); got == nil || got.HWND != 0 {
		t.Fatalf("窗口关闭后 HWND 应清零：%+v", got)
	}

	// 退回浏览器时改 mode。
	rewriteLockMode(modeBrowser, 0)
	if got := readLock(path); got == nil || got.Mode != modeBrowser {
		t.Fatalf("退回浏览器后 Mode 应为 %q：%+v", modeBrowser, got)
	}
}

// TestRewriteLockModeNoPath 没持有锁时（进程已经要退出）回写必须是空操作。
func TestRewriteLockModeNoPath(t *testing.T) {
	dropLockPath()
	// 不该 panic，也不该凭空造出一个锁文件。
	rewriteLockMode(modeWindow, 0x1234)
}

// TestAcquireInstanceLockSeesExisting 已有健康实例时，acquireInstanceLock 要把
// 带 mode/hwnd 的锁原样交出去。
func TestAcquireInstanceLockSeesExisting(t *testing.T) {
	// 起一个假实例回答 /api/health
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	port := ts.Listener.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "gui.lock")
	if err := writeLockInfo(path, lockInfo{PID: os.Getpid(), Port: port, Token: "live", Mode: modeWindow, HWND: 0x55}); err != nil {
		t.Fatal(err)
	}

	existing, release, err := acquireInstanceLock(path)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if existing == nil {
		t.Fatal("已有健康实例时应返回 existing")
	}
	if release != nil {
		t.Fatal("没有拿到锁时不该返回 release")
	}
	if existing.Mode != modeWindow || existing.HWND != 0x55 {
		t.Fatalf("锁里的新字段没带出来：%+v", existing)
	}
}

// TestLockInfoJSONShape 锁文件的 JSON 字段名要稳定（第二个实例跨版本读）。
func TestLockInfoJSONShape(t *testing.T) {
	b, err := json.Marshal(lockInfo{PID: 1, Port: 2, Token: "t", Mode: modeWindow, HWND: 3})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"pid", "port", "token", "mode", "hwnd"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("锁 JSON 缺字段 %q：%s", k, b)
		}
	}

	// 浏览器模式/零值时 mode、hwnd 应省略，老读取方不受影响。
	b2, _ := json.Marshal(lockInfo{PID: 1, Port: 2, Token: "t"})
	var m2 map[string]any
	if err := json.Unmarshal(b2, &m2); err != nil {
		t.Fatal(err)
	}
	if _, ok := m2["mode"]; ok {
		t.Fatalf("空 Mode 不该写进 JSON：%s", b2)
	}
	if _, ok := m2["hwnd"]; ok {
		t.Fatalf("零 HWND 不该写进 JSON：%s", b2)
	}
}
