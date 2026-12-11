// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package uploader

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// --- test doubles ---------------------------------------------------------

type invokerFunc func(ctx context.Context, input bin.Encoder, output bin.Decoder) error

func (f invokerFunc) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	return f(ctx, input, output)
}

// fakeFile is a minimal uploader.File: a rewindable in-memory reader.
type fakeFile struct {
	*bytes.Reader
	name string
	size int64
}

func newFakeFile(name, content string) *fakeFile {
	return &fakeFile{
		Reader: bytes.NewReader([]byte(content)),
		name:   name,
		size:   int64(len(content)),
	}
}

func (f *fakeFile) Name() string { return f.name }
func (f *fakeFile) Size() int64  { return f.size }

type fakeElem struct {
	file *fakeFile
	to   tg.InputPeerClass
}

func (e *fakeElem) File() File                                 { return e.file }
func (e *fakeElem) Thumb() (File, bool)                        { return nil, false }
func (e *fakeElem) Caption() (string, []tg.MessageEntityClass) { return "", nil }
func (e *fakeElem) To() tg.InputPeerClass                      { return e.to }
func (e *fakeElem) Thread() int                                { return 0 }
func (e *fakeElem) AsPhoto() bool                              { return false }

type fakeIter struct {
	elems []Elem
	i     int
	err   error
}

func (f *fakeIter) Next(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if f.i >= len(f.elems) {
		return false
	}

	f.i++
	return true
}

func (f *fakeIter) Value() Elem { return f.elems[f.i-1] }
func (f *fakeIter) Err() error  { return f.err }

// recordingProgress records the per-file result handed to OnDone.
type recordingProgress struct {
	mu   sync.Mutex
	done map[string]error
	adds []string
}

func newRecordingProgress() *recordingProgress {
	return &recordingProgress{done: make(map[string]error)}
}

func (p *recordingProgress) OnAdd(elem Elem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.adds = append(p.adds, elem.File().Name())
}

func (p *recordingProgress) OnUpload(Elem, ProgressState) {}

func (p *recordingProgress) OnDone(elem Elem, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done[elem.File().Name()] = err
}

func (p *recordingProgress) result(name string) (error, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	err, ok := p.done[name]
	return err, ok
}

// --- helpers --------------------------------------------------------------

func encodeInto(output bin.Decoder, v bin.Encoder) error {
	buf := &bin.Buffer{}
	if err := v.Encode(buf); err != nil {
		return err
	}
	return output.Decode(buf)
}

// uploadInvoker answers upload.saveFilePart and messages.sendMedia. fail is
// consulted with the bytes of the part being saved, so a single element can
// fail while the others succeed.
func uploadInvoker(fail func(part []byte) error) invokerFunc {
	return func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch req := input.(type) {
		case *tg.UploadSaveFilePartRequest:
			if fail != nil {
				if err := fail(req.Bytes); err != nil {
					return err
				}
			}
			return encodeInto(output, &tg.BoolTrue{})
		case *tg.MessagesSendMediaRequest:
			return encodeInto(output, &tg.Updates{})
		default:
			return errors.New("unexpected request type")
		}
	}
}

func newTestUploader(elems []Elem, fail func(part []byte) error) (*Uploader, *recordingProgress) {
	prog := newRecordingProgress()
	return New(Options{
		Client:   tg.NewClient(uploadInvoker(fail)),
		Threads:  1,
		Iter:     &fakeIter{elems: elems},
		Progress: prog,
	}), prog
}

// --- tests ----------------------------------------------------------------

// A failed upload used to be swallowed: the worker logged nothing and returned
// nil, so Upload returned nil and the GUI reported a successful task over a
// file list full of errors.
func TestUploadReportsFailures(t *testing.T) {
	bad := &fakeElem{file: newFakeFile("bad.txt", "bad"), to: &tg.InputPeerSelf{}}
	good := &fakeElem{file: newFakeFile("good.txt", "good"), to: &tg.InputPeerSelf{}}

	up, prog := newTestUploader([]Elem{bad, good}, func(part []byte) error {
		if bytes.Equal(part, []byte("bad")) {
			return errors.New("FILE_PART_INVALID: simulated")
		}
		return nil
	})

	err := up.Upload(context.Background(), 2)
	if err == nil {
		t.Fatal("Upload returned nil, want an aggregated error")
	}
	if !strings.Contains(err.Error(), "1 file(s) failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), "bad.txt") {
		t.Fatalf("error must name the failed file: %v", err)
	}
	if !strings.Contains(err.Error(), "FILE_PART_INVALID") {
		t.Fatalf("error must keep the real cause: %v", err)
	}

	// The failing file must reach the progress hook with its real error: the
	// GUI marks a file "error" from exactly this value.
	got, ok := prog.result("bad.txt")
	if !ok {
		t.Fatal("OnDone was never called for bad.txt")
	}
	if got == nil {
		t.Fatal("OnDone got nil for bad.txt, want the upload error")
	}

	// A failure must not stop the other files.
	if got, ok = prog.result("good.txt"); !ok || got != nil {
		t.Fatalf("good.txt OnDone = (%v, %v), want (nil, true)", got, ok)
	}
}

func TestUploadSucceedsWhenNothingFails(t *testing.T) {
	a := &fakeElem{file: newFakeFile("a.txt", "aaa"), to: &tg.InputPeerSelf{}}
	b := &fakeElem{file: newFakeFile("b.txt", "bbb"), to: &tg.InputPeerSelf{}}

	up, prog := newTestUploader([]Elem{a, b}, nil)

	if err := up.Upload(context.Background(), 2); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	for _, name := range []string{"a.txt", "b.txt"} {
		got, ok := prog.result(name)
		if !ok {
			t.Fatalf("OnDone was never called for %s", name)
		}
		if got != nil {
			t.Fatalf("%s reported %v, want success", name, got)
		}
	}
}

// A cancellation must stop the run and surface as an error: the iter stops
// handing out elements, and the in-flight worker sees the canceled context.
func TestUploadCanceledContext(t *testing.T) {
	elem := &fakeElem{file: newFakeFile("cancel.txt", "ccc"), to: &tg.InputPeerSelf{}}

	up, _ := newTestUploader([]Elem{elem}, func([]byte) error {
		return context.Canceled
	})

	err := up.Upload(context.Background(), 1)
	if err == nil {
		t.Fatal("Upload returned nil for a canceled upload")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want a context.Canceled error", err)
	}
}

// The iter error must not be masked by an aggregated failure.
func TestUploadIterError(t *testing.T) {
	up, _ := newTestUploader(nil, nil)
	up.opts.Iter = &fakeIter{err: errors.New("iter exploded")}

	err := up.Upload(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "iter exploded") {
		t.Fatalf("got %v, want the iter error", err)
	}
}

// Sanity: the fake file satisfies the uploader.File contract.
var _ File = (*fakeFile)(nil)
