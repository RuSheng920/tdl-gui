// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package gui

import "sync"

// 关闭询问只挂一次的原因：SetCloseHook 是进程级的窗口过程钩子，
// 而 runWindow 只会有一个窗口，所以用一个包级开关避免重复询问。
//
// 这个开关只有 Windows 的窗口实现会读（shell_windows.go 的 SetCloseHook），
// 所以整个实现跟着 windows 构建走；非 Windows 平台只有一个空实现
// （见 closeask_other.go），否则 GOOS=linux 的 lint 会把只写不读的变量
// 和只被 windows 文件调用的函数判成 dead code。
var (
	closeAskMu sync.Mutex
	// suppressCloseAsk 为 true 时点 × 不问直接退（用户已经从菜单/按钮选了「退出」）。
	suppressCloseAsk bool
)

// SuppressCloseAsk 让下一次关闭不再弹询问。
//
// 用途：用户主动点了界面上的「退出程序」或托盘菜单的「退出 tdl」，
// 这时再弹一次「要留在托盘吗」就是耍人。
func SuppressCloseAsk() {
	closeAskMu.Lock()
	suppressCloseAsk = true
	closeAskMu.Unlock()
}

func closeAskSuppressed() bool {
	closeAskMu.Lock()
	defer closeAskMu.Unlock()
	return suppressCloseAsk
}
