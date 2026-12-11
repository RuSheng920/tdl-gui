// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"fmt"
	"runtime/debug"
)

// LogPath 是窗口壳日志（gui.log）的完整路径，出错时提示用户去看它。
func LogPath() string { return guiLogPath() }

// recoverToDialogs 把 panic 变成「写日志 + 弹对话框」。
//
// windowsgui 构建双击运行时既没有控制台也看不到堆栈，一次 panic 就是
// 「点了没反应」。这里兜住所有 panic，至少把原因弹到屏幕上。
func recoverToDialogs(err *error) {
	p := recover()
	if p == nil {
		return
	}
	logf("panic: %v\n%s", p, debug.Stack())
	ShowError("tdl 启动失败", fmt.Sprintf(
		"程序内部错误：%v\n\n日志文件（含完整堆栈）：\n%s", p, LogPath()))
	*err = fmt.Errorf("panic: %v", p)
}
