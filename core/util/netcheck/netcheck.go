// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package netcheck

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/dcs"
	"golang.org/x/net/proxy"

	"github.com/iyear/tdl/core/util/netutil"
)

// DialFunc is the same shape as dcs.DialFunc, so one dialer can be shared by
// the checker, the gotd resolver and plain net/http.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Endpoint is one IPv4 Telegram data center entry.
type Endpoint struct {
	DC   int
	Addr string
}

// Result is the outcome of dialing a single endpoint.
type Result struct {
	Endpoint
	OK   bool
	Took time.Duration
	Err  error
}

// Dialer turns a tdl proxy flag value into a dial function. An empty string
// means "direct", anything unusable is an error (no silent fallback).
func Dialer(proxyURL string) (DialFunc, error) {
	if strings.TrimSpace(proxyURL) == "" {
		return proxy.Direct.DialContext, nil
	}
	d, err := netutil.NewProxy(proxyURL)
	if err != nil {
		return nil, err
	}
	return d.DialContext, nil
}

// Endpoints returns the production DC list, IPv4 only, deduplicated by DC id.
// It mirrors what the gotd resolver actually tries first.
func Endpoints() []Endpoint {
	var out []Endpoint
	seen := make(map[int]bool)
	for _, o := range dcs.Prod().Options {
		if o.Ipv6 || seen[o.ID] || o.IPAddress == "" || o.Port == 0 {
			continue
		}
		seen[o.ID] = true
		out = append(out, Endpoint{
			DC:   o.ID,
			Addr: net.JoinHostPort(o.IPAddress, strconv.Itoa(o.Port)),
		})
	}
	return out
}

// Probe dials every endpoint in parallel and returns the results in DC order.
// Endpoints are independent, so a broken one must not delay the rest.
func Probe(ctx context.Context, dial DialFunc, timeout time.Duration) []Result {
	eps := Endpoints()
	results := make([]Result, len(eps))
	done := make(chan int, len(eps))

	for i, ep := range eps {
		go func(i int, ep Endpoint) {
			dctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			start := time.Now()
			conn, err := dial(dctx, "tcp", ep.Addr)
			took := time.Since(start)

			if err == nil {
				_ = conn.Close()
			}
			results[i] = Result{Endpoint: ep, OK: err == nil, Took: took, Err: err}
			done <- i
		}(i, ep)
	}

	for range eps {
		<-done
	}
	return results
}

// Count returns how many endpoints answered.
func Count(results []Result) (ok, total int) {
	total = len(results)
	for _, r := range results {
		if r.OK {
			ok++
		}
	}
	return ok, total
}

// Report renders results the way doctor prints them.
func Report(results []Result) string {
	var b strings.Builder
	for _, r := range results {
		mark := "OK  "
		detail := r.Took.Round(time.Millisecond).String()
		if !r.OK {
			mark = "FAIL"
			detail = ShortErr(r.Err)
		}
		b.WriteString("DC")
		b.WriteString(strconv.Itoa(r.DC))
		b.WriteString("  ")
		b.WriteString(r.Addr)
		b.WriteString("  ")
		b.WriteString(mark)
		b.WriteString("  ")
		b.WriteString(detail)
		b.WriteString("\n")
	}
	return b.String()
}

// ShortErr keeps one line of an error, so a terminal dump stays readable.
func ShortErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ReplaceAll(err.Error(), "\n", " ")
	const limit = 120
	if len(msg) > limit {
		msg = msg[:limit] + "…"
	}
	return msg
}

// FirstFailure returns the first failure as a wrapped error, used to explain a
// total outage without dumping every attempt.
func FirstFailure(results []Result) error {
	for _, r := range results {
		if !r.OK {
			return errors.Wrapf(r.Err, "DC%d (%s)", r.DC, r.Addr)
		}
	}
	return nil
}
