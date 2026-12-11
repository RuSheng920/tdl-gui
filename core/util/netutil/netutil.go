// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package netutil

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/go-faster/errors"
	"github.com/iyear/connectproxy"
	"golang.org/x/net/proxy"
)

func init() {
	connectproxy.Register(&connectproxy.Config{
		InsecureSkipVerify: true,
	})
}

// Normalize turns the loose spellings people type on a phone into a URL that
// proxy.FromURL understands:
//
//	127.0.0.1:1080      -> socks5://127.0.0.1:1080
//	socks://h:1080      -> socks5://h:1080
//	socks5h://h:1080    -> socks5h://h:1080 (left alone)
//
// Everything that already carries a supported scheme is only trimmed. The
// Android shell does the same rewrite before spawning tdl; doing it here too
// keeps the CLI honest for everyone else.
func Normalize(proxyURL string) string {
	raw := strings.TrimSpace(proxyURL)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return "socks5://" + raw
	}
	if strings.HasPrefix(strings.ToLower(raw), "socks://") {
		return "socks5://" + raw[len("socks://"):]
	}
	return raw
}

var passwordPattern = regexp.MustCompile(`://([^:/@]+):[^@/]*@`)

// Redact hides the password of a proxy URL so it can be printed in diagnostics
// without leaking credentials into screenshots, logs or bug reports.
func Redact(proxyURL string) string {
	raw := strings.TrimSpace(proxyURL)
	if raw == "" {
		return ""
	}
	return passwordPattern.ReplaceAllString(raw, "://$1:***@")
}

// NewProxy parses a proxy URL into a dialer. Unlike the version this project
// shipped before, an unusable value is a hard error instead of a silent
// fallback to a direct connection: falling back made a typo look like a dead
// Telegram network ("Connecting to Telegram..." forever).
func NewProxy(proxyURL string) (proxy.ContextDialer, error) {
	raw := Normalize(proxyURL)
	if raw == "" {
		return nil, errors.New("empty proxy")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.Wrapf(err, "parse proxy %q", Redact(raw))
	}
	if u.Host == "" {
		return nil, errors.Errorf("proxy %q has no host (want proto://host:port)", Redact(raw))
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h", "http", "https":
	default:
		return nil, errors.Errorf("unsupported proxy scheme %q in %q (supported: socks5://, http://)",
			u.Scheme, Redact(raw))
	}
	if u.Port() == "" {
		return nil, errors.Errorf("proxy %q has no port (want e.g. socks5://127.0.0.1:1080)", Redact(raw))
	}

	dialer, err := proxy.FromURL(u, proxy.Direct)
	if err != nil {
		return nil, errors.Wrapf(err, "proxy from url %q", Redact(raw))
	}

	if d, ok := dialer.(proxy.ContextDialer); ok {
		return d, nil
	}

	return nil, errors.New("proxy dialer is not ContextDialer")
}
