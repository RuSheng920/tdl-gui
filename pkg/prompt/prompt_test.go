// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withStdin replaces os.Stdin with a pipe pre-filled with data and returns a
// function restoring the original descriptor. The package-level buffered reader
// rebinds itself to the new *os.File, so no extra plumbing is needed here.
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

func TestStringFromPipe(t *testing.T) {
	withStdin(t, "+8613800000000\n")
	got, err := String("Enter your phone number:", "+86 12345678900")
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8613800000000" {
		t.Fatalf("got %q", got)
	}
}

func TestPasswordFromPipe(t *testing.T) {
	withStdin(t, "s3cret\n")
	got, err := Password("Enter 2FA Password:")
	if err != nil {
		t.Fatal(err)
	}
	if got != "s3cret" {
		t.Fatalf("got %q", got)
	}
}

func TestEnvOverridesPipe(t *testing.T) {
	withStdin(t, "\n")
	t.Setenv("TDL_PHONE", "+8613900000000")
	got, err := String("Enter your phone number:", "", "TDL_PHONE")
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8613900000000" {
		t.Fatalf("got %q", got)
	}
}

func TestConfirmDefaultOnEOF(t *testing.T) {
	withStdin(t, "")
	ok, err := Confirm("continue?", true)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected default true")
	}
}

func TestConfirmExplicit(t *testing.T) {
	withStdin(t, "n\n")
	ok, err := Confirm("continue?", true)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("expected false")
	}
}

// TestSequentialReadsKeepBufferedData checks that two answers written in one
// burst are both delivered: the buffered reader must survive between questions.
func TestSequentialReadsKeepBufferedData(t *testing.T) {
	withStdin(t, "+8613712345678\n12345\n")

	phone, err := String("Enter your phone number:", "")
	if err != nil {
		t.Fatal(err)
	}
	code, err := String("Enter Code:", "")
	if err != nil {
		t.Fatal(err)
	}
	if phone != "+8613712345678" || code != "12345" {
		t.Fatalf("got phone=%q code=%q", phone, code)
	}
}

// TestIsTTYFalseForDevNull is the regression test for the Android case where a
// wrapper spawns tdl with stdin on /dev/null: it is a character device, but not
// a terminal, and must not be routed to survey.
func TestIsTTYFalseForDevNull(t *testing.T) {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = devNull
	t.Cleanup(func() {
		os.Stdin = old
		_ = devNull.Close()
	})

	if IsTTY() {
		t.Fatal("/dev/null must not be treated as a TTY")
	}
	if _, err := String("Enter your phone number:", ""); err == nil {
		t.Fatal("expected an explicit error instead of a survey failure")
	} else if !strings.Contains(err.Error(), "no input provided") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIsTTYFalseForRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "answers.txt")
	if err := os.WriteFile(path, []byte("+8611100000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() {
		os.Stdin = old
		_ = f.Close()
	})

	if IsTTY() {
		t.Fatal("a regular file must not be treated as a TTY")
	}
	got, err := String("Enter your phone number:", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "+8611100000000" {
		t.Fatalf("got %q", got)
	}
}
