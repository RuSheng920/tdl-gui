// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// fsEntry 是文件选择器里的一个条目。
type fsEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

// driveEntry 是一个可选的根（Windows 盘符 / Linux 挂载点）。
type driveEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// openPath 的 mode 取值，同时也是 /api/open 请求体里 mode 字段的合法值。
const (
	openModeDir  = "dir"
	openModeFile = "file"
	openModeURL  = "url"
)

// fsResp 是 GET /api/fs 的响应。
type fsResp struct {
	Path   string       `json:"path"`
	Parent string       `json:"parent"`
	Dirs   []fsEntry    `json:"dirs"`
	Files  []fsEntry    `json:"files"`
	Drives []driveEntry `json:"drives"`
}

// systemDirs 是文件选择器里不显示的系统目录。
// 键一律小写：Windows 实际给出的名字大小写不固定（回收站是 $RECYCLE.BIN，
// 而常量表里习惯写 $Recycle.Bin），用大小写敏感的比较会漏掉。
var systemDirs = map[string]struct{}{
	"$recycle.bin":              {},
	"system volume information": {},
	"$winreagent":               {},
	"config.msi":                {},
	"recovery":                  {},
	"$sysreset":                 {},
	"documents and settings":    {},
	"perflogs":                  {},
}

// maxFSEntries 限制单次返回的文件数，避免超大目录把响应撑爆。
const maxFSEntries = 5000

// handleFS 处理 GET /api/fs?path=...&files=1。
func (a *App) handleFS(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	q := r.URL.Query()
	rawPath := strings.TrimSpace(q.Get("path"))
	wantFiles := q.Get("files") == "1"

	resp := fsResp{
		Path:   rawPath,
		Dirs:   []fsEntry{},
		Files:  []fsEntry{},
		Drives: listDrives(),
	}

	// 空路径：只返回可选根目录（Windows 盘符 / Linux 挂载点）
	if rawPath == "" {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	dir := filepath.Clean(rawPath)
	if !filepath.IsAbs(dir) {
		writeError(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}

	st, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("路径不存在：%s", dir))
			return
		}
		writeError(w, http.StatusForbidden, fmt.Sprintf("无法访问：%s（%v）", dir, err))
		return
	}
	if !st.IsDir() {
		writeError(w, http.StatusBadRequest, "路径不是目录")
		return
	}

	resp.Path = dir
	resp.Parent = parentDir(dir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		writeError(w, http.StatusForbidden, fmt.Sprintf("无法读取目录：%v", err))
		return
	}

	for _, e := range entries {
		name := e.Name()
		if _, skip := systemDirs[strings.ToLower(name)]; skip {
			continue
		}

		full := filepath.Join(dir, name)

		if e.IsDir() {
			resp.Dirs = append(resp.Dirs, fsEntry{Name: name, Path: full})
			continue
		}

		// 符号链接指向目录时也当目录处理
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(full); err == nil && st.IsDir() {
				resp.Dirs = append(resp.Dirs, fsEntry{Name: name, Path: full})
				continue
			}
		}

		if !wantFiles {
			continue
		}

		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		resp.Files = append(resp.Files, fsEntry{Name: name, Path: full, Size: size})
	}

	sort.Slice(resp.Dirs, func(i, j int) bool {
		return strings.ToLower(resp.Dirs[i].Name) < strings.ToLower(resp.Dirs[j].Name)
	})
	sort.Slice(resp.Files, func(i, j int) bool {
		return strings.ToLower(resp.Files[i].Name) < strings.ToLower(resp.Files[j].Name)
	})

	if len(resp.Files) > maxFSEntries {
		resp.Files = resp.Files[:maxFSEntries]
	}
	if len(resp.Dirs) > maxFSEntries {
		resp.Dirs = resp.Dirs[:maxFSEntries]
	}

	writeJSON(w, http.StatusOK, resp)
}

// parentDir 返回上一级；已经是根目录时返回空串。
func parentDir(dir string) string {
	parent := filepath.Dir(dir)
	if parent == dir {
		return ""
	}
	// Windows 下 "D:\" 的上一级还是自己
	if filepath.VolumeName(parent) != "" && len(strings.TrimRight(parent, `\/`)) == 2 {
		return ""
	}
	return parent
}

// listDrives 枚举可选根目录。
func listDrives() []driveEntry {
	if runtime.GOOS == "windows" {
		return windowsDrives()
	}

	out := []driveEntry{{Name: "/", Path: "/"}}
	for _, p := range []string{"/vol1", "/vol2", "/vol3", "/mnt", "/media", "/home"} {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, driveEntry{Name: p, Path: p})
		}
	}
	return out
}

// windowsDrives 并发探测 A: 到 Z: 里真实存在的盘符。
//
// 有些盘符（空软驱、掉线的网络盘）会让 os.Stat 卡住几秒，所以整体等待
// 上限 800ms，超时就先用已探测到的结果。
func windowsDrives() []driveEntry {
	var (
		mu  sync.Mutex
		out []driveEntry
		wg  sync.WaitGroup
	)

	for c := 'A'; c <= 'Z'; c++ {
		p := string(c) + `:\`
		wg.Add(1)
		go func(p string) {
			defer wg.Done()

			st, err := os.Stat(p)
			if err != nil || !st.IsDir() {
				return
			}

			mu.Lock()
			out = append(out, driveEntry{Name: strings.TrimSuffix(p, `\`), Path: p})
			mu.Unlock()
		}(p)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(800 * time.Millisecond):
	}

	mu.Lock()
	res := append([]driveEntry(nil), out...)
	mu.Unlock()

	sort.Slice(res, func(i, j int) bool { return res[i].Path < res[j].Path })
	return res
}

// allowedPath 判断一个绝对路径是否在「本程序自己碰过的地方」之内。
//
// /api/open（mode=dir|file）和 /api/raw、/api/thumb 都会拿前端传来的路径去
// 打开文件或交给系统程序。虽然接口在 127.0.0.1 后面、又有 128 位随机 token，
// 但「能打开任意文件」仍然是个没必要的口子：一张带恶意页面的图、
// 一个被诱导访问的本地端口，就足够让 token 泄漏后变成任意文件读取/执行。
//
// 允许的范围：
//   - 配置里的下载目录（cfg.DownloadDir）；
//   - 本程序的数据目录（a.dataDir：gui.json / cache / export 都在里面）；
//   - 任何已有任务的 Dir（下载目录、上传源目录、导出的输出目录）。
//
// 显式拒绝：
//   - 非绝对路径；
//   - UNC 路径（\\server\share\...，会走网络凭据）；
//   - Windows 设备路径（\\.\、\\?\，能绕开路径规范化直达设备/超长路径）。
//
// 注意 GET /api/fs 不走这里：它是目录选择器，用户必须能浏览到任何盘符。
func (a *App) allowedPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	if isDeviceOrUNCPath(p) {
		return false
	}

	clean := filepath.Clean(p)

	roots := make([]string, 0, 8)
	if cfg := a.store.get(); strings.TrimSpace(cfg.DownloadDir) != "" {
		roots = append(roots, filepath.Clean(cfg.DownloadDir))
	}
	if strings.TrimSpace(a.dataDir) != "" {
		roots = append(roots, filepath.Clean(a.dataDir))
	}
	roots = append(roots, a.taskDirs()...)

	for _, root := range roots {
		if root == "" {
			continue
		}
		if underRoot(clean, root) {
			return true
		}
	}
	return false
}

// guardLocalPath 给「按路径读本地文件」的接口（/api/raw、/api/thumb）套上
// allowedPath 检查。
//
// 这两个 handler 本身在 gui/media.go 里（属于另一个 agent），所以不在那边插代码，
// 而是在路由表（gui/server.go）上包一层：统一入口、同一套 403 文案、同一处日志，
// 也不会和 media.go 里的改动打架。
func (a *App) guardLocalPath(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSpace(r.URL.Query().Get("path"))
		if !a.allowedPath(p) {
			logf("拒绝读取不在允许范围内的路径（%s）：%s", r.URL.Path, p)
			writeError(w, http.StatusForbidden, "这个路径不在本程序允许读取的范围内（下载目录、数据目录或已有任务的目录）")
			return
		}
		next(w, r)
	}
}

// taskDirs 返回所有已有任务的 Dir，以及每个任务里已完成文件的所在目录。
//
// 锁纪律：taskManager 的所有字段都在 m.mu 保护之下（见 gui/tasks.go），
// 这里只读 m.order / m.tasks，并且必须在持有 m.mu 时读——否则会和正在跑的
// downloadProgress 回调写 t.Files 撞上。taskManager 属于另一个 agent，
// 所以直接读字段，不给它加方法。
func (a *App) taskDirs() []string {
	if a.tasks == nil {
		return nil
	}

	a.tasks.mu.Lock()
	defer a.tasks.mu.Unlock()

	dirs := make([]string, 0, len(a.tasks.order))
	for _, id := range a.tasks.order {
		t := a.tasks.tasks[id]
		if t == nil {
			continue
		}
		if strings.TrimSpace(t.Dir) != "" {
			dirs = append(dirs, filepath.Clean(t.Dir))
		}
		// taskFile.Path（gui-state agent 新加的字段）给出的目录也算：导出任务的
		// 输出文件路径、下载文件被移动过位置等情况都靠它兜底。
		for _, f := range t.Files {
			if strings.TrimSpace(f.Path) == "" {
				continue
			}
			dirs = append(dirs, filepath.Dir(filepath.Clean(f.Path)))
		}
	}
	return dirs
}

// underRoot 判断 clean 是否在 root 之内（含 root 本身）。
//
// 只做字符串前缀比较（大小写不敏感，因为 Windows 路径不区分大小写），
// 不做 os.Stat：符号链接、junction 指向别处这种情况这里不拦，
// 拦的是「路径根本不该被这个接口碰到」这一类。
func underRoot(clean, root string) bool {
	root = filepath.Clean(root)
	if !strings.EqualFold(clean, root) {
		sep := string(filepath.Separator)
		if !strings.HasSuffix(root, sep) {
			root += sep
		}
		if !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(root)) {
			return false
		}
	}
	return true
}

// isDeviceOrUNCPath 判断路径是不是 UNC 路径或 Windows 设备路径。
//
// 两者都以两个反斜杠（或正斜杠）开头，都在拒绝之列：
//   - \\.\、\\?\  → 设备路径（\\.\PhysicalDrive0、\\?\C:\very\long\path）
//   - \\server\share → UNC 网络路径（会拿本机凭据去访问别人的机器）
//
// 正常被允许的路径都是盘符开头（C:\...）或 Linux 的 / 开头，永远不会是这两种。
func isDeviceOrUNCPath(p string) bool {
	if len(p) < 2 {
		return false
	}
	if (p[0] != '\\' && p[0] != '/') || (p[1] != '\\' && p[1] != '/') {
		return false
	}
	return true
}

// openReq 是 POST /api/open 的请求体。
type openReq struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

// handleOpen 处理 POST /api/open：用系统默认程序打开目录/文件/链接。
func (a *App) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req openReq
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	path := strings.TrimSpace(req.Path)
	if path == "" {
		writeError(w, http.StatusBadRequest, "路径不能为空")
		return
	}

	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = openModeDir
	}

	switch mode {
	case openModeURL:
		if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
			writeError(w, http.StatusBadRequest, "只支持 http/https 链接")
			return
		}
	case openModeDir, openModeFile:
		if !a.allowedPath(path) {
			logf("拒绝打开不在允许范围内的路径（mode=%s）：%s", mode, path)
			writeError(w, http.StatusForbidden, "这个路径不在本程序允许打开的范围内（下载目录、数据目录或已有任务的目录）")
			return
		}
		if _, err := os.Stat(path); err != nil {
			writeError(w, http.StatusNotFound, fmt.Sprintf("路径不存在：%s", path))
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "mode 只能是 dir / file / url")
		return
	}

	if err := openPath(path, mode); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// openPath 调用系统命令打开目标。失败返回错误，绝不 panic。
func openPath(path, mode string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "windows":
		if mode == openModeDir {
			cmd = exec.Command("explorer", path)
		} else {
			// rundll32 走文件关联，能正确处理带空格/中文的路径
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
		}
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开失败：%v", err)
	}

	// 不等待子进程结束，只回收资源，避免拉起浏览器/资源管理器时阻塞请求
	go func() {
		_ = cmd.Wait()
	}()

	return nil
}
