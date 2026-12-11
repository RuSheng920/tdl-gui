// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package consts

var (
	HomeDir            string
	DataDir            string
	LogPath            string
	ExtensionsPath     string
	ExtensionsDataPath string
	UploadThumbExt     = ".thumb"

	// Portable 为 true 表示数据目录不在默认的 %USERPROFILE%\.tdl，
	// 而是被 TDL_DATA_DIR 或 exe 旁边的 portable.txt 挪走了。
	// 绿色版靠它保证「除了自己的文件夹，哪里都不写」（例如 WebView2 用户数据）。
	Portable bool

	// DataDirError 记录解析/创建数据目录时遇到的问题；空字符串表示一切正常。
	//
	// 以前这里是 init() 里 panic：双击 tdl-gui.exe 时用户只会看到「点了没反应」。
	// 现在任何失败都降级到 os.TempDir()/tdl-<pid>，并把原因写在这里，
	// 由调用方（gui.Run）落到 gui.log 和 /api/state 里。
	DataDirError string

	// portableBuildMark 由构建期用 -ldflags -X 注入（便携版置为 "1"）。
	//
	// 便携版压缩包里只有一个 exe，没有 portable.txt 可放——所以「我是不是便携版」
	// 这件事必须烧进二进制本身。这样用户解压出来只有一个文件，双击就进便携模式，
	// 不可能因为误删/误改标记文件而悄悄把数据写回用户目录。
	//
	// 用 string 而不是 bool：go build 的 -X 只能给字符串变量赋值。
	portableBuildMark = ""
)

// PortableBuild 报告本二进制是不是构建期就烧成便携版的。
func PortableBuild() bool { return portableBuildMark != "" }
