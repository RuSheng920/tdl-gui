// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"fmt"
	"runtime"
	"time"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/iyear/tdl/core/util/netcheck"
	"github.com/iyear/tdl/core/util/netutil"
	"github.com/iyear/tdl/pkg/consts"
)

// probeTimeout is per DC. Telegram answers a TCP SYN in <1s anywhere sane;
// 6s leaves room for slow mobile networks without making a full scan painful.
const probeTimeout = 6 * time.Second

func NewDoctor() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose proxy settings and Telegram connectivity",
		Long: `Dial every production Telegram data center through the configured proxy
and report which ones answer. Useful when "login" hangs on "Connecting to
Telegram...": it tells a broken proxy apart from a blocked network.`,
		GroupID: groupTools.ID,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			raw := viper.GetString(consts.FlagProxy)

			_, _ = fmt.Fprintf(out, "tdl doctor\n")
			_, _ = fmt.Fprintf(out, "  version : %s\n", consts.Version)
			_, _ = fmt.Fprintf(out, "  runtime : %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

			dial, err := netcheck.Dialer(raw)
			if err != nil {
				_, _ = fmt.Fprintf(out, "  proxy   : %s\n", netutil.Redact(raw))
				_, _ = fmt.Fprintf(out, "  proxy   : INVALID → %v\n", err)
				_, _ = fmt.Fprintf(out, "\n代理地址无法解析，tdl 不会退回直连。\n"+
					"正确写法示例：socks5://127.0.0.1:1080 或 http://127.0.0.1:7890\n")
				return fmt.Errorf("proxy invalid: %v", err)
			}
			if raw == "" {
				_, _ = fmt.Fprintf(out, "  proxy   : (none, direct)\n")
			} else {
				_, _ = fmt.Fprintf(out, "  proxy   : %s\n", netutil.Redact(raw))
			}

			_, _ = fmt.Fprintf(out, "\nDialing Telegram DCs (timeout %s each, parallel):\n", probeTimeout)
			results := netcheck.Probe(ctx, dial, probeTimeout)
			_, _ = fmt.Fprint(out, netcheck.Report(results))

			ok, total := netcheck.Count(results)
			_, _ = fmt.Fprintf(out, "\nreachable: %d/%d\n", ok, total)

			if ok > 0 {
				_, _ = fmt.Fprintf(out, "RESULT: OK — Telegram is reachable on this device.\n")
				return nil
			}

			// Nothing answered. If a proxy was configured, check whether the
			// direct path works, so the report can say which half is broken.
			if raw != "" {
				direct := netcheck.Probe(ctx, mustDirect(), probeTimeout)
				dok, dtotal := netcheck.Count(direct)
				_, _ = fmt.Fprintf(out, "direct (no proxy): %d/%d\n", dok, dtotal)
				if dok > 0 {
					_, _ = fmt.Fprintf(out, "RESULT: 代理不通，但直连可用 —— 代理地址/账号错了，或代理进程没在监听。\n")
					return errors.New("proxy is unreachable while direct works: fix the proxy setting")
				}
			}

			_, _ = fmt.Fprintf(out, "RESULT: 所有 DC 都连不上 —— 这台设备的网络无法直连 Telegram。\n"+
				"  · 若代理是 App 级代理，需要 tdl 能访问到它的本地端口（先在 ⚙ 里探测本机代理）\n"+
				"  · 若代理是整机 VPN，确认 VPN 已连接并允许本应用通过\n"+
				"  · 也检查一下手机时间是否准确（偏差过大会导致握手失败）\n")
			if fail := netcheck.FirstFailure(results); fail != nil {
				return fmt.Errorf("no Telegram DC reachable (first failure: %s)", netcheck.ShortErr(fail))
			}
			return errors.New("no Telegram DC reachable")
		},
	}
}

func mustDirect() netcheck.DialFunc {
	d, err := netcheck.Dialer("")
	if err != nil {
		panic(err)
	}
	return d
}
