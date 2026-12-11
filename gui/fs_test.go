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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// newFSApp 建一个带 store 与 taskManager 的 App，用来测 allowedPath / handleFS。
func newFSApp(t *testing.T, downloadDir, dataDir string) *App {
	t.Helper()

	a := &App{
		log:     zap.NewNop(),
		dataDir: dataDir,
		hub:     newHub(),
		token:   "test-token",
		sess:    &session{},
	}
	a.store = &store{raw: map[string]json.RawMessage{}, cfg: defaultConfig()}
	a.store.cfg.DownloadDir = downloadDir
	a.tasks = newTaskManager(a)
	return a
}

// TestAllowedPathAcceptsDownloadDir 下载目录及其子路径放行。
func TestAllowedPathAcceptsDownloadDir(t *testing.T) {
	dl := t.TempDir()
	a := newFSApp(t, dl, t.TempDir())

	for _, p := range []string{
		dl,
		filepath.Join(dl, "a.mp4"),
		filepath.Join(dl, "sub", "b.jpg"),
	} {
		if !a.allowedPath(p) {
			t.Fatalf("下载目录内的路径应放行：%s", p)
		}
	}
}

// TestAllowedPathAcceptsDataDir 数据目录（gui.json / cache / export 都在里面）放行。
func TestAllowedPathAcceptsDataDir(t *testing.T) {
	data := t.TempDir()
	a := newFSApp(t, t.TempDir(), data)

	for _, p := range []string{
		data,
		filepath.Join(data, "cache", "localthumb-abc.jpg"),
		filepath.Join(data, "export", "chat.json"),
	} {
		if !a.allowedPath(p) {
			t.Fatalf("数据目录内的路径应放行：%s", p)
		}
	}
}

// TestAllowedPathAcceptsTaskDir 已有任务的 Dir 放行（上传源目录、导出输出目录）。
func TestAllowedPathAcceptsTaskDir(t *testing.T) {
	dl := t.TempDir()
	data := t.TempDir()
	taskDir := t.TempDir()

	a := newFSApp(t, dl, data)
	a.tasks.create("upload", "上传", taskDir)

	if !a.allowedPath(filepath.Join(taskDir, "video.mkv")) {
		t.Fatal("任务目录内的路径应放行")
	}
	// 与任务目录无关的地方仍然拒绝。
	if a.allowedPath(filepath.Join(t.TempDir(), "x.mp4")) {
		t.Fatal("任务目录之外不该放行")
	}
}

// TestAllowedPathRejectsUnrelated 无关的绝对路径必须拒绝。
func TestAllowedPathRejectsUnrelated(t *testing.T) {
	dl := t.TempDir()
	a := newFSApp(t, dl, t.TempDir())

	var outside string
	if home, err := os.UserHomeDir(); err == nil {
		outside = filepath.Join(home, "Desktop", "secret.txt")
	} else {
		outside = filepath.Join(t.TempDir(), "elsewhere", "secret.txt")
	}

	for _, p := range []string{
		outside,
		// 兄弟目录：前缀相同但不是子目录，不能靠字符串前缀蒙混过关。
		dl + "-evil",
		dl + "x",
		// 相对路径
		"relative/path.txt",
		"",
		"   ",
	} {
		if a.allowedPath(p) {
			t.Fatalf("这个路径不该放行：%q", p)
		}
	}
}

// TestAllowedPathRejectsUNCAndDevice UNC 与 Windows 设备路径必须拒绝。
func TestAllowedPathRejectsUNCAndDevice(t *testing.T) {
	a := newFSApp(t, t.TempDir(), t.TempDir())

	for _, p := range []string{
		`\\server\share\file.mp4`,
		`\\server\share`,
		`//server/share/file.mp4`,
		`\\.\PhysicalDrive0`,
		`\\.\C:\Windows\System32\cmd.exe`,
		`\\?\C:\Windows\System32\cmd.exe`,
		`\\?\UNC\server\share\file.mp4`,
		`//?/C:/Windows/System32/cmd.exe`,
	} {
		if a.allowedPath(p) {
			t.Fatalf("UNC/设备路径不该放行：%q", p)
		}
	}
}

// TestHandleOpenRejectsOutside 走一遍 handleOpen：不在允许范围内必须 403 + 中文说明，
// 且不能真的去启动任何进程。
func TestHandleOpenRejectsOutside(t *testing.T) {
	a := newFSApp(t, t.TempDir(), t.TempDir())

	// 用一个真实存在的文件，证明被拒绝的原因不是「文件不存在」。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{openModeDir, openModeFile} {
		body := `{"path":` + mustJSON(outside) + `,"mode":"` + mode + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/open", strings.NewReader(body))
		rec := httptest.NewRecorder()
		a.handleOpen(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("mode=%s 应返回 403，得到 %d：%s", mode, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "允许") {
			t.Fatalf("403 的说明应是中文的：%s", rec.Body.String())
		}
	}
}

// TestHandleOpenRejectsUNC UNC 路径同样 403。
func TestHandleOpenRejectsUNC(t *testing.T) {
	a := newFSApp(t, t.TempDir(), t.TempDir())

	body := `{"path":"\\\\server\\share\\x.mp4","mode":"file"}`
	req := httptest.NewRequest(http.MethodPost, "/api/open", strings.NewReader(body))
	rec := httptest.NewRecorder()
	a.handleOpen(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("UNC 路径应返回 403，得到 %d：%s", rec.Code, rec.Body.String())
	}
}

// TestHandleFSStaysUnrestricted GET /api/fs 是目录选择器，必须仍然能浏览任意目录。
func TestHandleFSStaysUnrestricted(t *testing.T) {
	a := newFSApp(t, t.TempDir(), t.TempDir())

	// 一个和下载目录/数据目录都无关的目录。
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "note.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/fs?path="+urlQuery(outside)+"&files=1", nil)
	rec := httptest.NewRecorder()
	a.handleFS(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/api/fs 必须保持不设限，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp fsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON：%v", err)
	}
	if resp.Path != filepath.Clean(outside) {
		t.Fatalf("path 不对：%q", resp.Path)
	}
	foundDir, foundFile := false, false
	for _, d := range resp.Dirs {
		if d.Name == "sub" {
			foundDir = true
		}
	}
	for _, f := range resp.Files {
		if f.Name == "note.txt" {
			foundFile = true
		}
	}
	if !foundDir || !foundFile {
		t.Fatalf("任意目录的内容应该都能列出：dirs=%+v files=%+v", resp.Dirs, resp.Files)
	}
}

// TestGuardLocalPathRejectsOutside /api/raw 与 /api/thumb 走 guardLocalPath：
// 不在允许范围内直接 403，不进到 media.go 的 handler。
func TestGuardLocalPathRejectsOutside(t *testing.T) {
	a := newFSApp(t, t.TempDir(), t.TempDir())

	reached := false
	guarded := a.guardLocalPath(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	outside := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/thumb?path="+urlQuery(outside), nil)
	rec := httptest.NewRecorder()
	guarded(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("应返回 403，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if reached {
		t.Fatal("被拒绝的请求不该进到下游 handler")
	}
}

// TestGuardLocalPathPassesDownloadDir 允许范围内的路径要放行到下游 handler。
func TestGuardLocalPathPassesDownloadDir(t *testing.T) {
	dl := t.TempDir()
	a := newFSApp(t, dl, t.TempDir())

	inside := filepath.Join(dl, "pic.jpg")
	if err := os.WriteFile(inside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	reached := false
	guarded := a.guardLocalPath(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/thumb?path="+urlQuery(inside), nil)
	rec := httptest.NewRecorder()
	guarded(rec, req)

	if !reached {
		t.Fatalf("允许范围内的路径应放行：%d %s", rec.Code, rec.Body.String())
	}
}

// mustJSON 把字符串编码成 JSON 字面量（含引号与转义）。
func mustJSON(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// urlQuery 手工做一次 query 转义（测试里不想为它引 net/url）。
func urlQuery(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.', r == '~':
			b.WriteRune(r)
		default:
			b.WriteString(percentEncode(string(r)))
		}
	}
	return b.String()
}

func percentEncode(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		out.WriteByte('%')
		out.WriteByte(hexDigits[s[i]>>4])
		out.WriteByte(hexDigits[s[i]&0x0f])
	}
	return out.String()
}
