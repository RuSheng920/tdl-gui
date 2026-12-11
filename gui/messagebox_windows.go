// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package gui

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procMessageBoxW = user32.NewProc("MessageBoxW")

// ShowError 弹一个原生错误对话框（置顶、红色叉）。
//
// windowsgui 构建没有控制台，启动失败时用户看到的只有「双击没反应」。
// 任何致命错误都经过这里，至少让人知道发生了什么、日志写在哪。
func ShowError(title, msg string) {
	t, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	m, err := windows.UTF16PtrFromString(msg)
	if err != nil {
		return
	}
	const (
		mbOK            = 0x00000000
		mbIconError     = 0x00000010
		mbSetForeground = 0x00010000
		mbTopMost       = 0x00040000
	)
	if err := procMessageBoxW.Find(); err != nil {
		// 极端情况下 user32 都拿不到：退回 stderr，至少留痕。
		_, _ = os.Stderr.WriteString("tdl gui: " + title + ": " + msg + "\n")
		return
	}
	_, _, _ = procMessageBoxW.Call(0,
		uintptr(unsafe.Pointer(m)),
		uintptr(unsafe.Pointer(t)),
		mbOK|mbIconError|mbSetForeground|mbTopMost,
	)
}
