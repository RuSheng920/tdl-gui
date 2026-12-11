// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

// newStoreApp 建一个只带 store 的 App，用来测 /api/config（不监听端口、不连 Telegram）。
func newStoreApp(t *testing.T, cfgPath string) *App {
	t.Helper()

	st, err := newStore(cfgPath)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	return &App{
		log:     zap.NewNop(),
		dataDir: filepath.Dir(cfgPath),
		store:   st,
		hub:     newHub(),
		token:   "test-token",
		// handleConfig 的 PUT 分支会 emitState → a.state() → a.sess.Snapshot()；
		// 这里没有 session，给一个空壳让它不至于 panic（sess 只读自己的字段）。
		sess: &session{},
	}
}

// putConfig 走一遍 PUT /api/config，返回响应码与响应体。
func putConfig(t *testing.T, a *App, patch string) (int, []byte) {
	t.Helper()

	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewBufferString(patch))
	rec := httptest.NewRecorder()
	a.handleConfig(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// TestCloseToTrayIsGoneButNotDropped 老 gui.json 里带 closeToTray 必须还能加载，
// 并且 PUT 其它字段时不能把这个未知键删掉（store 以 map 为唯一事实来源）。
func TestCloseToTrayIsGoneButNotDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	legacy := `{
		"downloadDir": "D:\\dl",
		"proxy": "",
		"threads": 4,
		"limit": 2,
		"poolSize": 8,
		"namespace": "default",
		"template": "{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}",
		"language": "zh-CN",
		"theme": "dark",
		"closeToTray": true
	}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	a := newStoreApp(t, path)
	cfg := a.store.get()
	if cfg.DownloadDir != `D:\dl` {
		t.Fatalf("已知字段没读出来：%+v", cfg)
	}
	if cfg.Threads != 4 || cfg.Theme != "dark" {
		t.Fatalf("已知字段值不对：%+v", cfg)
	}

	// PUT 只改一个字段：未知键必须原样留在文件里。
	code, body := putConfig(t, a, `{"threads":8}`)
	if code != http.StatusOK {
		t.Fatalf("PUT 应返回 200，得到 %d：%s", code, body)
	}
	if got := a.store.get().Threads; got != 8 {
		t.Fatalf("PUT 没有生效：threads=%d", got)
	}

	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(onDisk, &raw); err != nil {
		t.Fatalf("写回的 gui.json 不是合法 JSON：%v", err)
	}
	if _, ok := raw["closeToTray"]; !ok {
		t.Fatalf("PUT 把未知键 closeToTray 丢了：%s", onDisk)
	}
	if string(raw["closeToTray"]) != truthyTrue {
		t.Fatalf("closeToTray 的值被改动了：%s", raw["closeToTray"])
	}

	// 再确认：响应体里不再有 closeToTray（结构体字段已删除）。
	if bytes.Contains(body, []byte("closeToTray")) {
		t.Fatalf("Config 响应里不该再出现 closeToTray：%s", body)
	}
}

// TestUnknownKeysSurvivePut 任意未知键（不只是 closeToTray）都不能被 PUT 抹掉。
func TestUnknownKeysSurvivePut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	seed := `{"downloadDir":"D:\\dl","threads":4,"limit":2,"poolSize":8,"namespace":"default",` +
		`"template":"{{ .DialogID }}","language":"zh-CN","theme":"dark","someFutureKey":{"a":1}}`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	a := newStoreApp(t, path)
	if code, body := putConfig(t, a, `{"theme":"light"}`); code != http.StatusOK {
		t.Fatalf("PUT 失败：%d %s", code, body)
	}

	onDisk, _ := os.ReadFile(path)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(onDisk, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["someFutureKey"]; !ok {
		t.Fatalf("未知键 someFutureKey 被丢了：%s", onDisk)
	}
	if got := a.store.get().Theme; got != "light" {
		t.Fatalf("theme 应更新为 light，得到 %q", got)
	}
}

// TestPutDoesNotResurrectCloseToTray 前端就算还在发 closeToTray，它也只会被当成
// 未知键存下来，不会影响任何行为，也不会让 PUT 失败。
func TestPutDoesNotResurrectCloseToTray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	a := newStoreApp(t, path)

	code, body := putConfig(t, a, `{"closeToTray":true}`)
	if code != http.StatusOK {
		t.Fatalf("带未知键的 PUT 不该失败：%d %s", code, body)
	}
	if bytes.Contains(body, []byte("closeToTray")) {
		t.Fatalf("响应里不该有 closeToTray：%s", body)
	}

	onDisk, _ := os.ReadFile(path)
	if !bytes.Contains(onDisk, []byte("closeToTray")) {
		t.Fatalf("未知键应当被原样存下：%s", onDisk)
	}
}

// TestConfigShapeHasNoCloseToTray 默认配置序列化后不含 closeToTray。
func TestConfigShapeHasNoCloseToTray(t *testing.T) {
	b, err := json.Marshal(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("closeToTray")) {
		t.Fatalf("defaultConfig 里不该有 closeToTray：%s", b)
	}
}

// TestCorruptConfigIsSetAside gui.json 损坏时挪到 .bad，按默认值启动，不覆盖用户数据。
func TestCorruptConfigIsSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := newStore(path); err != nil {
		t.Fatalf("损坏的配置不该让启动失败：%v", err)
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Fatalf("损坏的文件应被挪到 .bad：%v", err)
	}
}
