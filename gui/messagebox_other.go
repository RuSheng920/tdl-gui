//go:build !windows

package gui

import "os"

// ShowError 在非 Windows 平台上只写 stderr——那边本来就有控制台。
func ShowError(title, msg string) {
	_, _ = os.Stderr.WriteString("tdl gui: " + title + ": " + msg + "\n")
}
