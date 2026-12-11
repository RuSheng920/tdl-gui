// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package login

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// withStdin replaces os.Stdin with a pipe holding data, simulating the Android
// wrapper (or `printf ... | tdl login`).
func withStdin(t *testing.T, data string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.WriteString(data); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		_ = r.Close()
	})
}

func TestPhoneBeforeConnectReadsPipe(t *testing.T) {
	withStdin(t, "+8613700000000\n")
	t.Setenv("TDL_PHONE", "")

	got, err := phoneBeforeConnect()
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8613700000000" {
		t.Fatalf("got %q", got)
	}
}

func TestPhoneBeforeConnectFromEnv(t *testing.T) {
	withStdin(t, "")
	t.Setenv("TDL_PHONE", "+8613811111111")

	got, err := phoneBeforeConnect()
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8613811111111" {
		t.Fatalf("got %q", got)
	}
}

func TestPhoneBeforeConnectClosedStdin(t *testing.T) {
	withStdin(t, "")
	t.Setenv("TDL_PHONE", "")

	_, err := phoneBeforeConnect()
	if err == nil {
		t.Fatal("expected an error for closed stdin")
	}
	if !strings.Contains(err.Error(), "phone number") {
		t.Fatalf("error should name the question: %v", err)
	}
}

// TestTermAuthUsesPreCollectedPhone makes sure the auth flow does not ask for
// the number a second time after it was already read before dialing.
func TestTermAuthUsesPreCollectedPhone(t *testing.T) {
	withStdin(t, "")
	t.Setenv("TDL_PHONE", "")

	got, err := termAuth{phone: "+8613999999999"}.Phone(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8613999999999" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveConnectTimeout(t *testing.T) {
	const fallback = nonInteractiveConnectTimeout
	interactive := 5 * time.Minute

	tests := []struct {
		name       string
		configured time.Duration
		tty        bool
		explicit   bool
		want       time.Duration
	}{
		{"tty keeps default", interactive, true, false, interactive},
		{"tty keeps explicit", 20 * time.Second, true, true, 20 * time.Second},
		{"pipe clamps default", interactive, false, false, fallback},
		{"pipe keeps explicit", 10 * time.Second, false, true, 10 * time.Second},
		{"pipe keeps short value", 15 * time.Second, false, false, 15 * time.Second},
		{"pipe clamps infinite", 0, false, false, fallback},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveConnectTimeout(tt.configured, tt.tty, tt.explicit); got != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}
