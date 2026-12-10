//go:build !windows

package gui

// 非 Windows 平台没有原生窗口，也就没有「点 × 时问要不要留在托盘」这件事
// （shell_other.go 的 runWindow 直接开浏览器）。这里保留同名函数只为让
// RequestQuit 在各平台编译一致，实际不做任何事。
func SuppressCloseAsk() {}
