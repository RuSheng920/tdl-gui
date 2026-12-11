// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// webFS 是前端静态资源：index.html / app.js / style.css / i18n.json / icon.png。
//
//go:embed web
var webFS embed.FS

// webRoot 是去掉 "web/" 前缀后的文件系统。
var webRoot = func() fs.FS {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		// embed 的内容是编译期固定的，这里不可能失败
		panic(err)
	}
	return sub
}()

// handleStatic 提供界面静态资源。
//
// 所有资源都 no-store：程序升级后用户刷新页面就能拿到新版本，
// 不会因为缓存看到旧界面去调新接口。
func (a *App) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}

	// 未注册的 /api/* 不能落到单页应用的 index.html 上，否则前端
	// 会拿到 200 + HTML，没法区分"接口不存在"和"接口返回空"
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}

	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}

	data, err := fs.ReadFile(webRoot, name)
	if err != nil {
		// 单页应用：未知路径一律回 index.html，由前端 hash 路由接管
		data, err = fs.ReadFile(webRoot, "index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("界面资源缺失，请重新构建"))
			return
		}
		name = "index.html"
	}

	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", contentTypeFor(name))
	h.Set("Content-Length", itoa(len(data)))

	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

// contentTypeFor 按扩展名返回 MIME，避免依赖系统注册表。
func contentTypeFor(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return mimePNG
	case ".jpg", ".jpeg":
		return mimeJPEG
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".map":
		return "application/json; charset=utf-8"
	}
	return mimeOctetStream
}

// itoa 是 strconv.Itoa 的简写，避免为一个数字再引依赖。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}

	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
