// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package login

import (
	"context"
	"net"
	"os"
	"time"

	"github.com/go-faster/errors"
	"github.com/spf13/viper"

	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/prompt"
)

//go:generate go-enum --values --names --flag --nocase

// Type
// ENUM(desktop, code, qr)
type Type int

type Options struct {
	Type     Type
	Desktop  string
	Passcode string
}

func Run(ctx context.Context, opts Options) error {
	switch opts.Type {
	case TypeDesktop:
		return Desktop(ctx, opts)
	case TypeCode:
		return Code(ctx)
	case TypeQr:
		return QR(ctx)
	default:
		return errors.Errorf("unsupported login type: %s", opts.Type)
	}
}

// nonInteractiveConnectTimeout bounds how long a non-interactive login (a GUI
// wrapper piping stdin, a script) waits for the Telegram connection before the
// failure is reported. The interactive default of 5 minutes is fine in a
// terminal, but on a phone it looks like the app simply hung.
const nonInteractiveConnectTimeout = 60 * time.Second

// connectTimeout returns the reconnect backoff budget handed to the client.
func connectTimeout() time.Duration {
	return resolveConnectTimeout(
		viper.GetDuration(consts.FlagReconnectTimeout),
		prompt.IsTTY(),
		viper.IsSet(consts.FlagReconnectTimeout),
	)
}

// resolveConnectTimeout clamps the implicit default in non-interactive mode and
// leaves anything the user configured explicitly untouched.
func resolveConnectTimeout(configured time.Duration, tty, explicit bool) time.Duration {
	if tty || explicit {
		return configured
	}
	if configured <= 0 || configured > nonInteractiveConnectTimeout {
		return nonInteractiveConnectTimeout
	}
	return configured
}

// connectHint explains a dial failure. gotd only says "dial failed: context
// deadline exceeded", which on a blocked network leaves the user without any
// idea of what to do; the wrapper surfaces this line to the phone screen.
func connectHint(err error) error {
	if err == nil {
		return nil
	}

	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		errors.As(err, &netErr) {
		return errors.Wrap(err, "cannot connect to Telegram: network unreachable or blocked, use --proxy if needed")
	}

	return err
}
