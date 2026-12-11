// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package gui

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
)

// 非 Windows 平台（Linux/macOS）没有 WebView2，RunWindow 直接开系统浏览器，
// 用来在开发机上联调后端和前端。窗口逻辑不在这里实现。

// runWindow 在非 Windows 上就是"开浏览器"，开完立即返回（不阻塞）。
func runWindow(rawURL string, opt WindowOptions) error {
	_ = opt // 标题/尺寸在浏览器里没有意义
	noteRunningMode(modeBrowser)
	return openInBrowser(rawURL)
}

// activateExisting 在非 Windows 上永远返回 false：这里没有原生窗口句柄，
// 第二个实例一律走「打开已有界面的浏览器标签页」。
func activateExisting(_ *lockInfo) bool { return false }

// openInBrowser 依次尝试 xdg-open / gio open / sensible-browser（macOS 用 open）。
// 全部走 argv 传参，不经过 shell。
func openInBrowser(rawURL string) error {
	candidates := [][]string{
		{"xdg-open", rawURL},
		{"gio", "open", rawURL},
		{"sensible-browser", rawURL},
		{"x-www-browser", rawURL},
	}
	if runtime.GOOS == "darwin" {
		candidates = append([][]string{{"open", rawURL}}, candidates...)
	}

	var errs []error
	for _, argv := range candidates {
		path, err := exec.LookPath(argv[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, argv[1:]...)
		if err := cmd.Start(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", argv[0], err))
			continue
		}
		go func() { _ = cmd.Wait() }()
		logf("已用 %s 打开浏览器（%s）", argv[0], redactURL(rawURL))
		return nil
	}
	if len(errs) == 0 {
		errs = append(errs, errors.New("没找到 xdg-open/gio/sensible-browser"))
	}
	return fmt.Errorf("启动浏览器失败：%w", errors.Join(errs...))
}
