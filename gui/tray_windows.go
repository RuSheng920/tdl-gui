// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package gui

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 托盘图标（Shell_NotifyIcon）+ 右键菜单。
//
// 为什么自己写而不引第三方托盘库：
//   - 只需要「一个图标 + 三项菜单」，引一个库要多背几千行；
//   - 托盘回调必须落在我们自己的窗口过程里（见 third_party/webview2 的
//     SetMessageHook），第三方库通常自己 CreateWindow 一个隐藏窗口，
//     反而和 WebView2 的消息循环打架。
//
// 线程约束：Shell_NotifyIcon 要求调用线程有消息循环，回调消息投递到指定 hwnd。
// 所以创建/移除都通过 webview.Dispatch 在窗口线程上执行。

const (
	// trayCallbackMsg 是托盘图标回调消息。从 WM_APP 起算并避开库自己用的线程消息。
	trayCallbackMsg = 0x8000 + 1

	// 托盘菜单项 ID。
	trayCmdShow = 40001
	trayCmdHide = 40002
	trayCmdQuit = 40003
)

// 托盘用到的 Win32 过程。shell32 / user32 本身在 shell_windows.go 里已声明，
// 这里只补托盘独有的，避免同名重复声明。
var (
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procLoadImageW       = user32.NewProc("LoadImageW")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
	procPostMessageW     = user32.NewProc("PostMessageW")
)

// notifyIconData 对应 NOTIFYICONDATAW。
type notifyIconData struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     windows.Handle
}

// point 对应 POINT。
type point struct {
	X, Y int32
}

const (
	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfGrayed    = 0x00000001
	mfDefault   = 0x00001000

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	wmLButtonUp = 0x0202
	wmRButtonUp = 0x0205

	// WM_COMMAND：菜单项被点中时回送到挂菜单的窗口，ID 在 wParam 低字。
	wmCommand = 0x0111

	// IDI_APPLICATION：没有内嵌图标时的退路。
	idiApplication = 32512

	// imageIcon / lrDefaultSize / lrShared：LoadImageW 的参数。
	imageIcon     = 1
	lrDefaultSize = 0x0040
	lrShared      = 0x8000

	// trayIconResID 是 exe 内嵌图标组的 ID（见 assets/win/rsrcgen 的 iconGroupID）。
	trayIconResID = 1
)

// tray 是一个托盘图标实例。
type tray struct {
	hwnd  windows.Handle
	added bool
	icon  windows.Handle
}

// newTray 创建托盘图标。必须在窗口线程调用。
func newTray(hwnd windows.Handle, tooltip string) *tray {
	t := &tray{hwnd: hwnd, icon: loadAppIcon()}

	nid := notifyIconData{
		CbSize:           uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:             hwnd,
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: trayCallbackMsg,
		HIcon:            t.icon,
	}
	copy(nid.SzTip[:], windows.StringToUTF16(tooltip))

	if r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid))); r != 0 {
		t.added = true
	}
	return t
}

// loadAppIcon 取 exe 内嵌图标；取不到就退系统默认图标（托盘不能没有图标）。
func loadAppIcon() windows.Handle {
	var hinstance windows.Handle
	// GetModuleHandleEx(0, nil, &h) 取本进程的模块句柄（等价于旧 API GetModuleHandle(NULL)）。
	if err := windows.GetModuleHandleEx(0, nil, &hinstance); err == nil && hinstance != 0 {
		r, _, _ := procLoadImageW.Call(uintptr(hinstance), trayIconResID, imageIcon, 0, 0, lrDefaultSize|lrShared)
		if r != 0 {
			return windows.Handle(r)
		}
	}
	if r, _, _ := procLoadIconW.Call(0, idiApplication); r != 0 {
		return windows.Handle(r)
	}
	return 0
}

// remove 把图标从托盘移除。重复调用安全。必须在窗口线程调用。
func (t *tray) remove() {
	if t == nil || !t.added {
		return
	}
	nid := notifyIconData{
		CbSize: uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:   t.hwnd,
		UID:    1,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	t.added = false
}

// handleMessage 处理托盘回调与菜单命令；handled=true 表示这条消息已消费。
// 只在窗口线程（窗口过程里）调用。
//
// 两条入口：
//   - trayCallbackMsg（WM_APP+1）：托盘图标上的鼠标事件，事件码在 lp 低字；
//   - WM_COMMAND：TrackPopupMenu 返回的菜单项 ID 在 wp 低字（因为菜单挂在
//     本窗口上，命令回送到本窗口）。之前这里误把消息号和菜单 ID 一起 switch，
//     导致右键菜单的「打开主窗口 / 退出」永远没反应。
func (t *tray) handleMessage(msg, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case trayCallbackMsg:
		event := lp & 0xFFFF
		switch event {
		case wmLButtonUp:
			fireTrayCommand(trayCmdShow) // 左键：把窗口叫回来
			return 0, true
		case wmRButtonUp:
			t.showMenu()
			return 0, true
		}
		return 0, true

	case wmCommand:
		id := int(wp & 0xFFFF)
		switch id {
		case trayCmdShow, trayCmdHide, trayCmdQuit:
			fireTrayCommand(id)
			return 0, true
		}
		return 0, false
	}
	return 0, false
}

// showMenu 在鼠标位置弹出右键菜单。
func (t *tray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()

	visible := t.isWindowVisible()

	if visible {
		_, _, _ = procAppendMenuW.Call(menu, mfString|mfGrayed, trayCmdShow, strPtr("打开主窗口"))
		_, _, _ = procAppendMenuW.Call(menu, mfString|mfDefault, trayCmdHide, strPtr("隐藏到托盘"))
	} else {
		_, _, _ = procAppendMenuW.Call(menu, mfString|mfDefault, trayCmdShow, strPtr("打开主窗口"))
	}
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayCmdQuit, strPtr("退出 tdl"))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// 托盘菜单必须先 SetForegroundWindow，否则点菜单外面菜单不会消失。
	_, _, _ = procSetForegroundWindow.Call(uintptr(t.hwnd))
	_, _, _ = procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmNoNotify|tpmReturnCmd,
		uintptr(pt.X), uintptr(pt.Y),
		0, uintptr(t.hwnd), 0,
	)
	// 老规矩：TrackPopupMenu 之后投个空消息，让菜单真正收起来。
	_, _, _ = procPostMessageW.Call(uintptr(t.hwnd), 0, 0, 0)
}

// strPtr 把 Go 字符串转成传给 Win32 的 UTF16 指针。
func strPtr(s string) uintptr {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return 0
	}
	return uintptr(unsafe.Pointer(p))
}

// isWindowVisible 报告窗口当前是否可见。
func (t *tray) isWindowVisible() bool {
	r, _, _ := procIsWindowVisible.Call(uintptr(t.hwnd))
	return r != 0
}

// 托盘动作回调由 runWindow 注入（让 tray 不依赖 webview 的具体类型）。
// 左键单击图标也走 trayCmdShow 这一条命令，所以这里只需要一个命令回调。
var (
	trayActionMu  sync.Mutex
	trayOnCommand func(int)
)

func setTrayActions(command func(int)) {
	trayActionMu.Lock()
	trayOnCommand = command
	trayActionMu.Unlock()
}

func fireTrayCommand(id int) {
	trayActionMu.Lock()
	fn := trayOnCommand
	trayActionMu.Unlock()
	if fn != nil {
		fn(id)
	}
}
