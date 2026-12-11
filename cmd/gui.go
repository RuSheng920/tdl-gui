// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/gui"
)

// NewGUI 是 `tdl gui` 子命令：启动本地图形界面（回环 HTTP + 窗口）。
func NewGUI() *cobra.Command {
	var (
		port    int
		server  bool
		browser bool
		open    bool
		window  bool
		noTray  bool
	)

	cmd := &cobra.Command{
		Use:     "gui",
		Short:   "Start the graphical interface",
		Long:    "启动图形界面：本地回环 HTTP 服务 + 窗口（Windows 用 WebView2，其它平台用默认浏览器）。",
		GroupID: groupTools.ID,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			err := gui.Run(ctx, gui.Options{
				Port:    port,
				Server:  server,
				Browser: browser,
				Open:    open,
				Window:  window,
				NoTray:  noTray,
				Logger:  logctx.From(ctx),
			})
			if err != nil {
				// windowsgui 构建没有控制台：错误必须在屏幕上可见，否则就是「双击没反应」。
				gui.ShowError("tdl 启动失败", err.Error()+"\n\n日志文件：\n"+gui.LogPath())
			}
			return err
		},
	}

	cmd.Flags().IntVar(&port, "port", 0, "监听端口，0 表示随机端口")
	cmd.Flags().BoolVar(&server, "server", false, "只启动 HTTP 服务，不打开窗口（实际端口写入 <dataDir>/gui-port.txt）")
	cmd.Flags().BoolVar(&browser, "browser", false, "强制用系统默认浏览器打开界面，不用窗口")
	cmd.Flags().BoolVar(&open, "open", false, "启动后自动打开界面（server/browser 模式下即打开浏览器）")
	cmd.Flags().BoolVar(&window, "window", false, "显式要求用 WebView2 窗口（现在每次启动都会重试窗口，这个开关只多写一行日志）")
	cmd.Flags().BoolVar(&noTray, "no-tray", false, "不创建托盘图标，关闭窗口即退出（默认最小化到托盘）")

	return cmd
}
