// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/iyear/tdl/core/util/netcheck"
)

const (
	// probeTimeout 是单个 DC 的探测超时（与 cmd/doctor.go 一致）。
	probeTimeout = 6 * time.Second
	// doctorTotal 是整个自检的总超时。
	doctorTotal = 20 * time.Second
)

// checkResult 是自检的一项结果。
type checkResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	MS     int64  `json:"ms"`
}

// doctorResp 是 POST /api/doctor 的响应。
type doctorResp struct {
	Checks []checkResult `json:"checks"`
	OK     bool          `json:"ok"`
}

// handleDoctor 处理 POST /api/doctor：探测本机到 Telegram 的连通性。
func (a *App) handleDoctor(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	checks := a.runDoctor()

	resp := doctorResp{Checks: checks, OK: true}
	for _, c := range checks {
		if !c.OK {
			resp.OK = false
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// runDoctor 复用 app/login 的 preflight 思路：先解析 DNS，再逐个 DC 建 TCP。
func (a *App) runDoctor() []checkResult {
	cfg := a.store.get()

	ctx, cancel := context.WithTimeout(a.ctx, doctorTotal)
	defer cancel()

	checks := make([]checkResult, 0, 8)

	// 1. 代理配置是否可用（只在填了代理时检查）
	if strings.TrimSpace(cfg.Proxy) != "" {
		start := time.Now()
		_, err := netcheck.Dialer(cfg.Proxy)
		checks = append(checks, checkResult{
			Name:   "代理配置",
			OK:     err == nil,
			Detail: proxyDetail(err, cfg.Proxy),
			MS:     time.Since(start).Milliseconds(),
		})
	}

	// 2. DNS 解析：Telegram 的 API 域名
	dnsCtx, dnsCancel := context.WithTimeout(ctx, 5*time.Second)
	start := time.Now()
	addrs, err := net.DefaultResolver.LookupHost(dnsCtx, "telegram.org")
	dnsCancel()

	var dnsDetail string
	switch {
	case err != nil:
		dnsDetail = fmt.Sprintf("解析 telegram.org 失败：%v（tdl 直连 DC IP，域名解析失败不一定是致命的）", err)
	case len(addrs) == 0:
		dnsDetail = "解析 telegram.org 没有返回地址"
	default:
		dnsDetail = fmt.Sprintf("telegram.org → %s", strings.Join(addrs, ", "))
	}
	checks = append(checks, checkResult{
		Name:   "DNS 解析",
		OK:     err == nil && len(addrs) > 0,
		Detail: dnsDetail,
		MS:     time.Since(start).Milliseconds(),
	})

	// 3. 逐个 DC 建 TCP（走代理时就是用代理拨号）
	dial, err := netcheck.Dialer(cfg.Proxy)
	if err != nil {
		checks = append(checks, checkResult{
			Name:   "Telegram 连接",
			OK:     false,
			Detail: fmt.Sprintf("拨号器创建失败：%v", err),
		})
		return checks
	}

	results := netcheck.Probe(ctx, dial, probeTimeout)
	for _, res := range results {
		detail := "连接成功"
		if !res.OK {
			detail = fmt.Sprintf("连接失败：%s", netcheck.ShortErr(res.Err))
		}
		checks = append(checks, checkResult{
			Name:   fmt.Sprintf("Telegram DC%d (%s)", res.DC, res.Addr),
			OK:     res.OK,
			Detail: detail,
			MS:     res.Took.Milliseconds(),
		})
	}

	if ok, total := netcheck.Count(results); ok == 0 {
		checks = append(checks, checkResult{
			Name:   "结论",
			OK:     false,
			Detail: fmt.Sprintf("%d 个 DC 全部不可达，请检查网络、代理或系统防火墙", total),
		})
	} else {
		checks = append(checks, checkResult{
			Name:   "结论",
			OK:     true,
			Detail: fmt.Sprintf("%d/%d 个 DC 可达", ok, total),
		})
	}

	// 4. 系统时间偏差（可选）：拿 HTTP Date 头比对本地时钟
	checks = append(checks, checkClockSkew(ctx))

	return checks
}

func proxyDetail(err error, proxy string) string {
	if err != nil {
		return fmt.Sprintf("代理地址不合法：%v", err)
	}
	return "代理可用：" + redactProxy(proxy)
}

// redactProxy 去掉代理 URL 里的账号密码。
func redactProxy(proxy string) string {
	if at := strings.LastIndex(proxy, "@"); at >= 0 {
		if scheme := strings.Index(proxy, "://"); scheme >= 0 && scheme < at {
			return proxy[:scheme+3] + "***@" + proxy[at+1:]
		}
	}
	return proxy
}

// checkClockSkew 用一个 HTTPS 请求的 Date 头估算本机时间偏差。
//
// Telegram 的登录对时间偏差敏感（密钥签名会失效），偏差超过 2 分钟提示失败。
// 拿不到网络时间时只报告「跳过」，不影响整体结论。
func checkClockSkew(ctx context.Context) checkResult {
	const name = "系统时间"

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, "https://telegram.org/", nil)
	if err != nil {
		return checkResult{Name: name, OK: true, Detail: "跳过（无法构造请求）"}
	}

	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return checkResult{Name: name, OK: true, Detail: "跳过（无法获取网络时间，可忽略）"}
	}
	defer func() { _ = resp.Body.Close() }()

	serverTime, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return checkResult{Name: name, OK: true, Detail: "跳过（响应里没有 Date 头）"}
	}

	// 用请求往返的一半补偿网络延迟：把服务端时间加回半个 RTT，
	// 再和本地当前时间比，差值就是时钟偏移（time.Until 等价于 t.Sub(time.Now())）。
	skew := time.Until(serverTime.Add(time.Since(start) / 2))
	abs := skew
	if abs < 0 {
		abs = -abs
	}

	if abs > 2*time.Minute {
		return checkResult{
			Name:   name,
			OK:     false,
			Detail: fmt.Sprintf("本机时间与网络时间相差 %s，请校准系统时间，否则可能导致登录失败", abs.Round(time.Second)),
			MS:     time.Since(start).Milliseconds(),
		}
	}

	return checkResult{
		Name:   name,
		OK:     true,
		Detail: fmt.Sprintf("时间偏差 %s，正常", abs.Round(time.Second)),
		MS:     time.Since(start).Milliseconds(),
	}
}
