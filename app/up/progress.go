// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package up

import (
	"fmt"
	"os"
	"sync"

	"github.com/fatih/color"
	"github.com/go-faster/errors"
	pw "github.com/jedib0t/go-pretty/v6/progress"

	"github.com/iyear/tdl/core/uploader"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/utils"
)

// progress 是 up 内部的进度外壳。
//
// pw != nil 时是 CLI 的终端进度条；pw == nil 时是 GUI 注入的进度实现
// （Options.Progress），此时只做收尾工作（关文件、--rm 删除）并把事件转发出去。
type progress struct {
	pw       pw.Writer
	trackers *sync.Map // map[tuple]*pw.Tracker
	delegate uploader.Progress
}

type tuple struct {
	name string
	to   int64
}

func newProgress(p pw.Writer, delegate uploader.Progress) *progress {
	return &progress{
		pw:       p,
		trackers: &sync.Map{},
		delegate: delegate,
	}
}

func (p *progress) OnAdd(elem uploader.Elem) {
	if p.pw != nil {
		tracker := prog.AppendTracker(p.pw, utils.Byte.FormatBinaryBytes, p.processMessage(elem), elem.File().Size())
		p.trackers.Store(p.tuple(elem), tracker)
	}

	if p.delegate != nil {
		p.delegate.OnAdd(elem)
	}
}

func (p *progress) OnUpload(elem uploader.Elem, state uploader.ProgressState) {
	if t := p.tracker(elem); t != nil {
		t.UpdateTotal(state.Total)
		t.SetValue(state.Uploaded)
	}

	if p.delegate != nil {
		p.delegate.OnUpload(elem, state)
	}
}

func (p *progress) OnDone(elem uploader.Elem, err error) {
	e := elem.(*iterElem)
	t := p.tracker(elem)

	if cerr := p.closeFile(e); cerr != nil {
		werr := errors.Wrap(cerr, "close file")
		p.fail(t, elem, werr)
		p.notifyDone(elem, werr)
		return
	}

	if err != nil {
		werr := errors.Wrap(err, "progress")
		p.fail(t, elem, werr)
		p.notifyDone(elem, werr)
		return
	}

	if e.remove {
		if rerr := os.Remove(e.file.File.Name()); rerr != nil {
			werr := errors.Wrap(rerr, "remove file")
			p.fail(t, elem, werr)
			p.notifyDone(elem, werr)
			return
		}
	}

	p.notifyDone(elem, nil)
}

// tracker 返回 Elem 对应的终端进度条，GUI 模式下（pw == nil）返回 nil。
func (p *progress) tracker(elem uploader.Elem) *pw.Tracker {
	if p.pw == nil {
		return nil
	}

	tracker, ok := p.trackers.Load(p.tuple(elem))
	if !ok {
		return nil
	}

	return tracker.(*pw.Tracker)
}

func (p *progress) notifyDone(elem uploader.Elem, err error) {
	if p.delegate != nil {
		p.delegate.OnDone(elem, err)
	}
}

func (p *progress) closeFile(e *iterElem) error {
	if err := e.file.Close(); err != nil {
		return errors.Wrap(err, "close file")
	}

	if e.thumb != nil {
		if err := e.thumb.Close(); err != nil {
			return errors.Wrap(err, "close thumb")
		}
	}

	return nil
}

func (p *progress) fail(t *pw.Tracker, elem uploader.Elem, err error) {
	if p.pw != nil {
		p.pw.Log(color.RedString("%s error: %s", p.elemString(elem), err.Error()))
	}
	if t != nil {
		t.MarkAsErrored()
	}
}

func (p *progress) tuple(elem uploader.Elem) tuple {
	return tuple{elem.(*iterElem).file.File.Name(), elem.(*iterElem).to.ID()}
}

func (p *progress) processMessage(elem uploader.Elem) string {
	return p.elemString(elem)
}

func (p *progress) elemString(elem uploader.Elem) string {
	e := elem.(*iterElem)
	return fmt.Sprintf("%s -> %s(%d)", e.file.File.Name(), e.to.VisibleName(), e.to.ID())
}
