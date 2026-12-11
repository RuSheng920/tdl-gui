// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package gui

import (
	"golang.org/x/sys/windows"
)

// 关闭窗口时的三选一询问。
//
// 为什么用 MessageBox 而不是 TaskDialog：
//   本来想用 TaskDialogIndirect（能写自定义按钮标签，更好看），但在这台机器上
//   无论怎么调都返回 E_INVALIDARG(0x80070057)，连最小配置（只有标题+正文+
//   一个 OK）也一样。排查下来不是结构体布局问题（字段逐个核对过，cbSize=176
//   与 Windows 定义一致），更像是 comctl32 的 TaskDialog 需要的那套初始化
//   在纯 Go 进程里没满足。
//
//   MessageBox 是 user32 的老接口，任何 Windows 上都能用，且 MB_YESNOCANCEL
//   天然就是三选一。代价是按钮标签是系统的「是/否/取消」，所以正文里必须
//   逐条写清「是 = 托盘、否 = 退出、取消 = 取消」。
//
// 必须在窗口线程调用：MessageBox 是模态的，自己泵消息循环。

// closeChoice 是用户在关闭询问里点了什么。
type closeChoice int

const (
	closeChoiceCancel closeChoice = iota
	closeChoiceTray
	closeChoiceExit
)

// askCloseChoice 弹三选一，返回用户的选择。
//
// parent 用来让对话框模态挂在主窗口上；传 0 也行（居中到屏幕）。
//
// 任何异常都按「取消」处理：关不掉窗口最多是没关成，误退出却是断下载。
func askCloseChoice(parent windows.Handle) closeChoice {
	const (
		mbYesNoCancel   = 0x00000003
		mbIconQuestion  = 0x00000020
		mbSetForeground = 0x00010000
		mbTopMost       = 0x00040000

		idYes    = 6
		idNo     = 7
		idCancel = 2
	)

	msg := "要把 tdl 留在托盘里继续下载吗？\n\n" +
		"【是】     最小化到托盘：窗口收起，下载任务继续跑。\n" +
		"                 之后点托盘图标就能把窗口叫回来。\n\n" +
		"【否】     退出程序：直接结束，正在下载的任务会被中断。\n\n" +
		"【取消】 什么都不做，窗口留着。"

	r, _, _ := procMessageBoxW.Call(
		uintptr(parent),
		strPtr(msg),
		strPtr("关闭 tdl"),
		mbYesNoCancel|mbIconQuestion|mbSetForeground|mbTopMost,
	)
	switch r {
	case idYes:
		return closeChoiceTray
	case idNo:
		return closeChoiceExit
	case idCancel:
		return closeChoiceCancel
	default:
		// 对话框被强行关掉（例如从任务管理器结束 explorer）也当取消。
		return closeChoiceCancel
	}
}
