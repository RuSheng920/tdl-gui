// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/gabriel-vasile/mimetype"
	"github.com/go-faster/errors"
	pw "github.com/jedib0t/go-pretty/v6/progress"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/util/fsutil"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/utils"
)

// progress 是 dl 内部的进度外壳。
//
// 两种模式：
//   - pw != nil（CLI）：和上游完全一致，用 go-pretty 画终端进度条；
//   - pw == nil（GUI 注入了 Options.Progress）：不画任何东西，只做 resume 记账
//     （it.Finish）、临时文件重命名（donePost）等必须由 dl 完成的工作，
//     并把 OnAdd/OnDownload/OnDone 转发给注入的实现。
//
// 之所以不能直接把注入的 Progress 传给 downloader，是因为临时文件重命名
// 和 resume 记账都依赖 dl 包内私有状态，丢掉它们会导致 .tmp 文件不落地。
type progress struct {
	pw       pw.Writer
	trackers *sync.Map // map[ID]*pw.Tracker
	opts     Options

	it *iter
}

func newProgress(p pw.Writer, it *iter, opts Options) *progress {
	return &progress{
		pw:       p,
		trackers: &sync.Map{},
		opts:     opts,
		it:       it,
	}
}

func (p *progress) OnAdd(elem downloader.Elem) {
	if p.pw != nil {
		tracker := prog.AppendTracker(p.pw, utils.Byte.FormatBinaryBytes, p.processMessage(elem), elem.File().Size())
		p.trackers.Store(elem.(*iterElem).id, tracker)
	}

	if p.opts.Progress != nil {
		p.opts.Progress.OnAdd(elem)
	}
}

// NoTerminalProgressBar tells the downloader that nothing renders a terminal
// progress bar for this progress, so it must not sleep 200ms per file waiting
// for a final render that will never happen (core/downloader/progress.go).
func (p *progress) NoTerminalProgressBar() bool {
	return p.pw == nil
}

func (p *progress) OnDownload(elem downloader.Elem, state downloader.ProgressState) {
	if t := p.tracker(elem); t != nil {
		t.UpdateTotal(state.Total)
		t.SetValue(state.Downloaded)
	}

	if p.opts.Progress != nil {
		p.opts.Progress.OnDownload(elem, state)
	}
}

func (p *progress) OnDone(elem downloader.Elem, err error) {
	e := elem.(*iterElem)
	t := p.tracker(elem)

	if err != nil {
		// Keep the partial file: the next run resumes from it instead of
		// downloading the whole file again. Only drop a torn tail part that a
		// failed write may have left behind.
		if st, serr := e.to.Stat(); serr == nil {
			if off := st.Size() - st.Size()%downloader.MaxPartSize; off < st.Size() {
				_ = e.to.Truncate(off)
			}
		}

		if cerr := e.to.Close(); cerr != nil {
			err = errors.Wrapf(err, "close file: %v", cerr)
		}

		if !errors.Is(err, context.Canceled) { // don't report user cancel
			p.fail(t, elem, errors.Wrap(err, "progress"))
		}

		p.notifyDone(elem, err)
		return
	}

	if cerr := e.to.Close(); cerr != nil {
		err = errors.Wrap(cerr, "close file")
		p.fail(t, elem, err)
		p.notifyDone(elem, err)
		return
	}

	// The downloader only reports success after writing every byte, but check
	// the file on disk too: a silently truncated file is worse than a visible
	// error, and this is the last point where a bad file can be caught before
	// it is renamed into place.
	if st, serr := os.Stat(e.to.Name()); serr != nil {
		err = errors.Wrap(serr, "stat file")
		p.fail(t, elem, err)
		p.notifyDone(elem, err)
		return
	} else if e.file.Size > 0 && st.Size() != e.file.Size {
		err = errors.Errorf("file size mismatch: got %d, want %d", st.Size(), e.file.Size)
		p.fail(t, elem, err)
		p.notifyDone(elem, err)
		return
	}

	p.it.Finish(e.logicalPos)

	if err := p.donePost(e); err != nil {
		err = errors.Wrap(err, "post file")
		p.fail(t, elem, err)
		p.notifyDone(elem, err)
		return
	}

	p.notifyDone(elem, nil)
}

// tracker 返回 Elem 对应的终端进度条，GUI 模式下（pw == nil）返回 nil。
func (p *progress) tracker(elem downloader.Elem) *pw.Tracker {
	if p.pw == nil {
		return nil
	}

	tracker, ok := p.trackers.Load(elem.(*iterElem).id)
	if !ok {
		return nil
	}

	return tracker.(*pw.Tracker)
}

// notifyDone 把完成事件转发给 GUI 注入的进度实现。
func (p *progress) notifyDone(elem downloader.Elem, err error) {
	if p.opts.Progress != nil {
		p.opts.Progress.OnDone(elem, err)
	}
}

func (p *progress) donePost(elem *iterElem) error {
	newfile := strings.TrimSuffix(filepath.Base(elem.to.Name()), tempExt)

	if p.opts.RewriteExt {
		mime, err := mimetype.DetectFile(elem.to.Name())
		if err != nil {
			return errors.Wrap(err, "detect mime")
		}
		ext := mime.Extension()
		if ext != "" && (filepath.Ext(newfile) != ext) {
			newfile = fsutil.GetNameWithoutExt(newfile) + ext
		}
	}

	newpath := filepath.Join(filepath.Dir(elem.to.Name()), newfile)
	if err := os.Rename(elem.to.Name(), newpath); err != nil {
		return errors.Wrap(err, "rename file")
	}

	// Set file modification time to message date if available
	if elem.file.Date > 0 {
		fileTime := time.Unix(elem.file.Date, 0)
		if err := os.Chtimes(newpath, fileTime, fileTime); err != nil {
			return errors.Wrap(err, "set file time")
		}
	}

	return nil
}

func (p *progress) fail(t *pw.Tracker, elem downloader.Elem, err error) {
	if p.pw != nil {
		p.pw.Log(color.RedString("%s error: %s", p.elemString(elem), err.Error()))
	}
	if t != nil {
		t.MarkAsErrored()
	}
}

func (p *progress) processMessage(elem downloader.Elem) string {
	return p.elemString(elem)
}

func (p *progress) elemString(elem downloader.Elem) string {
	e := elem.(*iterElem)
	return fmt.Sprintf("%s(%d):%d -> %s",
		e.from.VisibleName(),
		e.from.ID(),
		e.fromMsg.ID,
		strings.TrimSuffix(e.to.Name(), tempExt))
}
