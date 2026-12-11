// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package login

import (
	"context"
	"fmt"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/viper"

	"github.com/iyear/tdl/core/util/netcheck"
	"github.com/iyear/tdl/core/util/netutil"
	"github.com/iyear/tdl/pkg/consts"
)

// preflightTimeout bounds the whole check: DCs are dialed in parallel, so this
// is the worst case for a dead network, not the sum.
const preflightTimeout = 6 * time.Second

// preflight proves that at least one Telegram DC answers before we hand the
// user to gotd's login flow. Without it a broken proxy or a blocked network
// looks like an infinite "Connecting to Telegram...": gotd retries forever and
// the auth prompt (phone / QR) is only reached after a ready connection.
func preflight(ctx context.Context) error {
	raw := viper.GetString(consts.FlagProxy)

	dial, err := netcheck.Dialer(raw)
	if err != nil {
		color.Red("代理配置无效：%v", err)
		color.Yellow("请在 ⚙ 里检查代理地址，形如 socks5://127.0.0.1:1080 或 http://127.0.0.1:7890")
		return fmt.Errorf("invalid proxy: %v", err)
	}

	if raw != "" {
		color.Yellow("Checking Telegram reachability via %s ...", netutil.Redact(raw))
	} else {
		color.Yellow("Checking Telegram reachability (direct) ...")
	}

	results := netcheck.Probe(ctx, dial, preflightTimeout)
	ok, total := netcheck.Count(results)
	if ok > 0 {
		color.Green("Telegram reachable (%d/%d DC answered)", ok, total)
		return nil
	}

	color.Red("无法连接 Telegram：0/%d 个 DC 有响应", total)
	if fail := netcheck.FirstFailure(results); fail != nil {
		color.Red("  首个错误：%s", netcheck.ShortErr(fail))
	}
	color.Yellow("请确认：")
	color.Yellow("  · 代理地址与端口正确（可在 ⚙ 里点「探测本机代理」）")
	color.Yellow("  · 代理进程正在运行，且允许本应用访问其本地端口")
	color.Yellow("  · 若用整机 VPN，VPN 已连接并允许本应用通过")
	color.Yellow("  · 手机系统时间准确（偏差过大会导致握手失败）")
	color.Yellow("可随时点「网络自检」查看完整诊断。")

	return fmt.Errorf("telegram unreachable: %s", netcheck.ShortErr(netcheck.FirstFailure(results)))
}
