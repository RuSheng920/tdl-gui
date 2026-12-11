// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os"
	"os/signal"
	"strings"

	surveyterm "github.com/AlecAivazis/survey/v2/terminal"
	"github.com/fatih/color"
	"github.com/go-faster/errors"
	"github.com/spf13/cobra"
	"go.etcd.io/bbolt"

	"github.com/iyear/tdl/cmd"
)

// defaultCmd 是"没有子命令"时要自动补上的子命令。
//
// 普通构建为空，保持原 CLI 行为（tdl 不带参数就是打印帮助）；
// windowsgui 构建由 main_gui.go 在 init 里设成 "gui"。
var defaultCmd string

// consolePrepare 在「像命令行用法」时把标准输出接回调用者的控制台。
//
// 普通构建（带控制台的 tdl.exe）不需要它，保持 nil；
// windowsgui 构建（单文件便携版）由 console_windows.go 在 init 里填上，
// 这样同一个 exe 既能双击开窗口，也能在 cmd 里 `tdl-gui.exe dl ...` 打印输出。
var consolePrepare func()

func main() {
	if consolePrepare != nil {
		consolePrepare()
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	humanizeErrors := map[error]string{
		bbolt.ErrTimeout:        "Current database is used by another process, please terminate it first",
		surveyterm.InterruptErr: "Interrupted",
	}

	root := cmd.New()
	// gui 子命令在 main 里注册，避免改动 cmd/root.go 里与其它分支共享的命令列表
	root.AddCommand(cmd.NewGUI())

	// 双击启动（没有任何参数）时自动进 gui
	if len(os.Args) == 1 && defaultCmd != "" {
		root.SetArgs([]string{defaultCmd})
	}

	// 图形版还允许「直接跟参数」：tdl-gui.exe --no-tray / --port 8080。
	// 这些 flag 挂在 gui 子命令上，不补子命令的话 cobra 会在根上找不到它们，
	// 而 windowsgui 构建没有控制台，用户只会看到「双击没反应」。
	// 只在没有任何参数命中已知子命令时才补，保证 tdl-gui.exe dl --url ... 照旧走 CLI。
	if defaultCmd != "" && len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "-") {
		if !hasKnownSubcommand(root, os.Args[1:]) {
			root.SetArgs(append([]string{defaultCmd}, os.Args[1:]...))
		}
	}

	if err := root.ExecuteContext(ctx); err != nil {
		for e, m := range humanizeErrors {
			if errors.Is(err, e) {
				color.Red("%s", m)
				os.Exit(1)
			}
		}

		color.Red("Error: %+v", err)
		os.Exit(1)
	}
}

// hasKnownSubcommand 判断参数里是否出现了已注册的子命令名。
// 只用于「参数以 - 开头时该不该补 gui 子命令」，所以遇到第一个非 flag 词就够了。
func hasKnownSubcommand(root *cobra.Command, args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		for _, c := range root.Commands() {
			if c.Name() == a || c.HasAlias(a) {
				return true
			}
		}
		return false
	}
	return false
}
