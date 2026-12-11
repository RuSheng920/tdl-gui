// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windowsgui && windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// windowsgui 子系统的 exe 双击不弹黑框，但这也意味着从 cmd/PowerShell 里
// 带参数调用它时，printf 出来的东西没有地方可去。
//
// 单个便携版 exe 要同时承担两件事：双击 = 开窗口，`tdl dl ...` = 命令行。
// 所以带参数启动时先 AttachConsole(ATTACH_PARENT_PROCESS) 挂到调用者的控制台，
// 再把 stdout/stderr 接回标准句柄——之后 CLI 输出就能正常显示。
//
// 注意：Windows Terminal / PowerShell 下 AttachConsole 之后光标还在父进程那一行，
// 输出会和提示符粘连（cmd 的经典毛病），所以这里补一个换行，让它看着像正常输出。

const (
	attachParentProcess = ^uintptr(0) // (DWORD)-1

	stdOutputHandle = ^uintptr(10) // (DWORD)-10
	stdErrorHandle  = ^uintptr(11) // (DWORD)-11
)

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole    = kernel32.NewProc("AttachConsole")
	procGetStdHandle     = kernel32.NewProc("GetStdHandle")
	procSetStdHandle     = kernel32.NewProc("SetStdHandle")
	procCreateFileW      = kernel32.NewProc("CreateFileW")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
)

// attachParentConsole 尝试挂到调用者控制台。成功返回 true。
func attachParentConsole() bool {
	r, _, _ := procAttachConsole.Call(attachParentProcess)
	return r != 0
}

// reopenStdStreams 把 stdout/stderr 重新指向控制台设备。
//
// 生成 windowsgui 程序时，运行时里 os.Stdout/os.Stderr 指向的是无效句柄，
// 直接 fmt.Println 不会报错但也不会显示。这里必须把 CONOUT$ 塞进标准句柄，
// 再让 os 包重新取一次。
func reopenStdStreams() {
	conout, err := syscall.UTF16PtrFromString("CONOUT$")
	if err != nil {
		return
	}
	const (
		genericWrite = 0x40000000
		openExisting = 3
	)
	h, _, _ := procCreateFileW.Call(
		uintptr(unsafe.Pointer(conout)),
		genericWrite,
		0x00000002, // FILE_SHARE_WRITE
		0, openExisting, 0, 0,
	)
	if h == invalidHandle {
		return
	}
	_, _, _ = procSetStdHandle.Call(stdOutputHandle, h)
	_, _, _ = procSetStdHandle.Call(stdErrorHandle, h)
}

const invalidHandle = ^uintptr(0)

// prepareConsole 是「像命令行用法」时挂控制台的入口。
//
// 判断依据：有参数（双击时 os.Args 长度为 1）。这样双击不会闪出黑框。
func prepareConsole() {
	if len(os.Args) <= 1 {
		return
	}
	if !attachParentConsole() {
		// 没有父控制台（例如从资源管理器拖参数、或从快捷方式带参数启动）：
		// 什么都不做，GUI 子命令照样能弹窗口。
		return
	}
	reopenStdStreams()
	// 让输出从新的一行开始，别和父进程的提示符粘在一起。
	_, _ = os.Stdout.WriteString("\n")
}

func init() { consolePrepare = prepareConsole }
