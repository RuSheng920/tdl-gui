// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/uploader"
)

// newTestApp 建一个只用来测任务管理器的 App（不监听端口、不连 Telegram）。
func newTestApp(t *testing.T) (*App, context.CancelFunc) {
	app, cancel := newTestAppNoPump(t)
	go app.tasks.pump(app.ctx)
	return app, cancel
}

// newTestAppNoPump 不起 pump：测 flush 合并推送时要自己数事件数，
// 后台 ticker 会把计数搅乱。
func newTestAppNoPump(t *testing.T) (*App, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	app := &App{ctx: ctx, log: zap.NewNop(), hub: newHub()}
	app.tasks = newTaskManager(app)

	return app, cancel
}

// waitTask 等任务进入期望状态（最多 3 秒）。
func waitTask(t *testing.T, m *taskManager, id, want string) Task {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, task := range m.list() {
			if task.ID == id {
				if task.Status == want {
					return task
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, task := range m.list() {
		if task.ID == id {
			t.Fatalf("任务 %s 状态为 %s，期望 %s", id, task.Status, want)
		}
	}
	t.Fatalf("任务 %s 不存在，期望状态 %s", id, want)
	return Task{}
}

// TestTaskSameKindSerial 验证同类任务串行跑（viper 全局参数会互相串）。
func TestTaskSameKindSerial(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	var concurrent, maxConcurrent atomic.Int32

	run := func(ctx context.Context) error {
		cur := concurrent.Add(1)
		for {
			old := maxConcurrent.Load()
			if cur <= old || maxConcurrent.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
		concurrent.Add(-1)
		return nil
	}

	var ids []string
	for i := 0; i < 3; i++ {
		task := app.tasks.create("download", "test", t.TempDir())
		ids = append(ids, task.ID)
		app.tasks.submit(task, run)
	}

	for _, id := range ids {
		waitTask(t, app.tasks, id, "done")
	}
	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("同类任务并发数 = %d，期望 1", got)
	}
}

// TestTaskDifferentKindParallel 验证不同类任务可以同时跑。
func TestTaskDifferentKindParallel(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	var running atomic.Int32
	started := make(chan struct{}, 2)

	run := func(ctx context.Context) error {
		running.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		running.Add(-1)
		return ctx.Err()
	}

	dl := app.tasks.create("download", "dl", t.TempDir())
	up := app.tasks.create("upload", "up", t.TempDir())
	app.tasks.submit(dl, run)
	app.tasks.submit(up, run)

	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("两个不同类任务没有同时启动")
		}
	}

	if err := app.tasks.cancel(dl.ID); err != nil {
		t.Fatalf("取消下载任务失败：%v", err)
	}
	if err := app.tasks.cancel(up.ID); err != nil {
		t.Fatalf("取消上传任务失败：%v", err)
	}

	waitTask(t, app.tasks, dl.ID, "canceled")
	waitTask(t, app.tasks, up.ID, "canceled")
}

// TestTaskCancelQueued 验证排队中的任务可以直接取消，且不会真正执行。
func TestTaskCancelQueued(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	block := make(chan struct{})
	defer close(block)

	first := app.tasks.create("download", "first", t.TempDir())
	app.tasks.submit(first, func(ctx context.Context) error {
		<-block
		return nil
	})
	waitTask(t, app.tasks, first.ID, "running")

	second := app.tasks.create("download", "second", t.TempDir())
	executed := atomic.Bool{}
	app.tasks.submit(second, func(ctx context.Context) error {
		executed.Store(true)
		return nil
	})

	if err := app.tasks.cancel(second.ID); err != nil {
		t.Fatalf("取消排队任务失败：%v", err)
	}
	waitTask(t, app.tasks, second.ID, "canceled")

	if executed.Load() {
		t.Fatal("被取消的排队任务仍然执行了")
	}
}

// TestTaskErrorAndRemove 验证失败状态、错误文案与删除规则。
func TestTaskErrorAndRemove(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	task := app.tasks.create("export", "boom", t.TempDir())
	app.tasks.submit(task, func(ctx context.Context) error {
		return errors.New("导出失败：磁盘已满")
	})

	done := waitTask(t, app.tasks, task.ID, "error")
	if done.Error == "" {
		t.Fatal("失败任务没有错误信息")
	}

	if err := app.tasks.remove(task.ID); err != nil {
		t.Fatalf("删除已结束任务失败：%v", err)
	}
	if len(app.tasks.list()) != 0 {
		t.Fatalf("删除后还剩 %d 个任务", len(app.tasks.list()))
	}

	if err := app.tasks.cancel("nope"); err == nil {
		t.Fatal("取消不存在的任务应当报错")
	}
}

// TestTaskTrim 验证任务上限：超过 200 条时淘汰最旧的已结束任务。
func TestTaskTrim(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	for i := 0; i < maxTasks+10; i++ {
		task := app.tasks.create("export", "t", t.TempDir())
		app.tasks.submit(task, func(ctx context.Context) error { return nil })
		waitTask(t, app.tasks, task.ID, "done")
	}

	if n := len(app.tasks.list()); n > maxTasks {
		t.Fatalf("任务数 %d 超过上限 %d", n, maxTasks)
	}
}

// ---------------------------------- 进度计数器 ----------------------------------

// fakeDlFile 实现 downloader.File，测试里只需要 Size()。
type fakeDlFile struct{ size int64 }

func (f *fakeDlFile) Location() tg.InputFileLocationClass {
	return &tg.InputDocumentFileLocation{ID: 1}
}
func (f *fakeDlFile) Size() int64 { return f.size }
func (f *fakeDlFile) DC() int     { return 2 }

// fakeWriterAt 实现 io.WriterAt（下载器的 To()），测试里不需要真写。
type fakeWriterAt struct{}

func (fakeWriterAt) WriteAt(p []byte, off int64) (int, error) { return len(p), nil }

// fakeDlElem 实现 downloader.Elem（不实现 Resumer/Refresher）。
type fakeDlElem struct {
	name string
	size int64
}

func (e *fakeDlElem) File() downloader.File { return &fakeDlFile{size: e.size} }
func (e *fakeDlElem) To() io.WriterAt       { return fakeWriterAt{} }
func (e *fakeDlElem) AsTakeout() bool       { return false }

// Name 让 downloadElemInfo 能拿到文件名（真实的 app/dl iterElem 也有这个方法）。
func (e *fakeDlElem) Name() string { return e.name }

// fakeUpFile 实现 uploader.File。
type fakeUpFile struct {
	name string
	size int64
}

func (f *fakeUpFile) Read(p []byte) (int, error)     { return 0, io.EOF }
func (f *fakeUpFile) Seek(int64, int) (int64, error) { return 0, nil }
func (f *fakeUpFile) Name() string                   { return f.name }
func (f *fakeUpFile) Size() int64                    { return f.size }

// fakeUpElem 实现 uploader.Elem。
type fakeUpElem struct {
	name string
	size int64
}

func (e *fakeUpElem) File() uploader.File { return &fakeUpFile{name: e.name, size: e.size} }
func (e *fakeUpElem) Thumb() (uploader.File, bool) {
	return nil, false
}
func (e *fakeUpElem) Caption() (string, []tg.MessageEntityClass) { return "", nil }
func (e *fakeUpElem) To() tg.InputPeerClass                      { return &tg.InputPeerSelf{} }
func (e *fakeUpElem) Thread() int                                { return 0 }
func (e *fakeUpElem) AsPhoto() bool                              { return false }

// TestDownloadProgressCounters 检查下载计数：3 个文件、2 个成功 1 个失败
// → ItemsTotal == 3、ItemsDone == 2（失败的那个不能算完成）。
func TestDownloadProgressCounters(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	dir := t.TempDir()
	task := app.tasks.create("download", "dl", dir)
	p := &downloadProgress{m: app.tasks, t: task}

	elems := []*fakeDlElem{
		{name: "a.jpg", size: 100},
		{name: "b.jpg", size: 200},
		{name: "c.jpg", size: 300},
	}
	for _, e := range elems {
		p.OnAdd(e)
	}
	p.OnDone(elems[0], nil)
	p.OnDone(elems[1], nil)
	p.OnDone(elems[2], errors.New("网络断了"))

	snap := app.tasks.list()[0]
	if snap.ItemsTotal != 3 {
		t.Fatalf("ItemsTotal=%d，期望 3", snap.ItemsTotal)
	}
	if snap.ItemsDone != 2 {
		t.Fatalf("ItemsDone=%d，期望 2（失败文件不能算完成）", snap.ItemsDone)
	}
	// Path 必须是 Dir+Name（契约字段，前端拿它做预览）。
	for i, f := range snap.Files {
		want := filepath.Join(dir, elems[i].name)
		if f.Path != want {
			t.Fatalf("files[%d].Path=%q，期望 %q", i, f.Path, want)
		}
	}
}

// TestUploadProgressCounters 检查上传计数：原来 `if ItemsTotal == 0 { ItemsTotal++ }`
// 会把条目数永远卡在 1。
func TestUploadProgressCounters(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	task := app.tasks.create("upload", "up", t.TempDir())
	p := &uploadProgress{m: app.tasks, t: task}

	elems := []*fakeUpElem{
		{name: "a.jpg", size: 100},
		{name: "b.jpg", size: 200},
		{name: "c.jpg", size: 300},
	}
	for _, e := range elems {
		p.OnAdd(e)
	}
	p.OnDone(elems[0], nil)
	p.OnDone(elems[1], nil)
	p.OnDone(elems[2], errors.New("上传失败"))

	snap := app.tasks.list()[0]
	if snap.ItemsTotal != 3 {
		t.Fatalf("ItemsTotal=%d，期望 3（不能卡在 1）", snap.ItemsTotal)
	}
	if snap.ItemsDone != 2 {
		t.Fatalf("ItemsDone=%d，期望 2", snap.ItemsDone)
	}
}

// TestExecFinalizeCountsRealFiles 检查 exec 收尾不再谎报 ItemsDone == ItemsTotal：
// 勾了 10 条消息、下载器只落下 8 个文件行，界面必须看到 8/10（而不是 10/10）。
func TestExecFinalizeCountsRealFiles(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	task := app.tasks.create("download", "dl", t.TempDir())
	progress := &downloadProgress{m: app.tasks, t: task}

	// 模拟 ResumeHook：先报「挑了 10 条、已续传 3 条」。
	app.tasks.mu.Lock()
	task.ItemsTotal = 10
	task.ItemsDone = 3
	app.tasks.mu.Unlock()

	// 实际只有 8 个文件会落盘，其中 1 个失败。
	elems := make([]*fakeDlElem, 8)
	for i := range elems {
		elems[i] = &fakeDlElem{name: fmt.Sprintf("f%d.bin", i), size: 100}
		progress.OnAdd(elems[i])
	}
	for i := 0; i < 7; i++ {
		progress.OnDone(elems[i], nil)
	}
	progress.OnDone(elems[7], errors.New("FILE_REFERENCE_EXPIRED"))

	app.tasks.submit(task, func(ctx context.Context) error { return nil })

	done := waitTask(t, app.tasks, task.ID, "done")
	if done.ItemsTotal != 10 {
		t.Fatalf("ItemsTotal=%d，期望保留 10（max(ItemsTotal, len(Files))）", done.ItemsTotal)
	}
	if done.ItemsDone != 7 {
		t.Fatalf("ItemsDone=%d，期望 7（只数 status==done 的文件行）", done.ItemsDone)
	}
	if done.TotalBytes != 800 || done.DoneBytes != 700 {
		t.Fatalf("bytes total=%d done=%d，期望 800/700", done.TotalBytes, done.DoneBytes)
	}
}

// TestExecCancelIntentWins 检查取消意图压过 ctx.Err()：
// cancel() 记下 cancelRequested 之后，即使 run() 恰好返回 nil（文件其实全下完了），
// 任务也报 canceled，并且字节数/条目数会被重算（不保留旧数字）。
func TestExecCancelIntentWins(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	task := app.tasks.create("download", "dl", t.TempDir())
	progress := &downloadProgress{m: app.tasks, t: task}

	elems := []*fakeDlElem{{name: "a.bin", size: 100}, {name: "b.bin", size: 200}}
	for _, e := range elems {
		progress.OnAdd(e)
	}
	progress.OnDone(elems[0], nil)

	started := make(chan struct{})
	release := make(chan struct{})
	app.tasks.submit(task, func(ctx context.Context) error {
		close(started)
		<-release
		return nil // 文件其实已经全下完
	})
	<-started

	if err := app.tasks.cancel(task.ID); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	close(release)

	got := waitTask(t, app.tasks, task.ID, "canceled")
	if got.ItemsTotal != 2 || got.ItemsDone != 1 {
		t.Fatalf("canceled 后 ItemsTotal=%d ItemsDone=%d，期望 2/1", got.ItemsTotal, got.ItemsDone)
	}
	if got.TotalBytes != 300 || got.DoneBytes != 100 {
		t.Fatalf("canceled 后 bytes total=%d done=%d，期望 300/100（必须重算）", got.TotalBytes, got.DoneBytes)
	}
	if got.Speed != 0 {
		t.Fatalf("Speed=%d，期望 0", got.Speed)
	}
}

// TestSetHelpersUnderLock 验证两个加锁写助手：setResumed / setOutput。
// 与 pump/flush 并发跑（配合 -race）时不能有数据竞争。
func TestSetHelpersUnderLock(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	task := app.tasks.create("export", "exp", t.TempDir())
	app.tasks.setResumed(task.ID, true)
	app.tasks.setOutput(task.ID, filepath.Join(t.TempDir(), "out.json"), []taskFile{{
		Name:   "out.json",
		Path:   filepath.Join(t.TempDir(), "out.json"),
		Status: "running",
	}})

	snap := app.tasks.list()[0]
	if !snap.Resumed {
		t.Fatal("setResumed 没生效")
	}
	if len(snap.Files) != 1 || snap.Files[0].Name != "out.json" {
		t.Fatalf("setOutput 没生效：%+v", snap.Files)
	}

	// 不存在的 ID 不能 panic。
	app.tasks.setResumed("nope", true)
	app.tasks.setOutput("nope", "x", nil)
}

// TestHandlerShapedSequenceRace 复现 HTTP 处理函数那一串写操作
// （create → setResumed → setOutput → submit）并让它与 pump/flush 并发跑。
// 原来直接写 t.Resumed / t.outFile / t.Files 是数据竞争，go vet 查不出来，
// 只有 go test -race 会报。
func TestHandlerShapedSequenceRace(t *testing.T) {
	app, cancel := newTestApp(t)
	defer cancel()

	block := make(chan struct{})

	const n = 40
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		dir := t.TempDir()
		task := app.tasks.create("export", fmt.Sprintf("exp-%d", i), dir)
		ids = append(ids, task.ID)

		app.tasks.setResumed(task.ID, false)
		out := filepath.Join(dir, "out.json")
		app.tasks.setOutput(task.ID, out, []taskFile{{Name: "out.json", Path: out, Status: "running"}})
		app.tasks.submit(task, func(ctx context.Context) error {
			<-block
			return nil
		})
	}

	// 同时从另一个 goroutine 反复 list()/flush()，逼出读写交叉。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = app.tasks.list()
			app.tasks.flush()
		}
	}()
	<-done

	// 放行所有 run()，让任务收尾。
	close(block)

	for _, id := range ids {
		waitTask(t, app.tasks, id, "done")
	}
}

// countTaskEvents 抽干 hub 缓冲里已到达的 task 事件并计数。
func countTaskEvents(c *hubClient) int {
	n := 0
	for {
		select {
		case ev := <-c.ch:
			if ev.name == "task" {
				n++
			}
		default:
			return n
		}
	}
}

// TestFlushCoalesces 检查 flush 合并推送：结构没变、字节/速度变化不超过阈值时
// 不再重推整份快照（原来每 200ms 都编码一次最多 200 行文件并推给每个订阅者）。
func TestFlushCoalesces(t *testing.T) {
	app, cancel := newTestAppNoPump(t)
	defer cancel()

	sub := app.hub.subscribe()
	defer app.hub.unsubscribe(sub)

	task := app.tasks.create("download", "dl", t.TempDir())

	app.tasks.mu.Lock()
	task.Status = "running"
	task.startedAt = time.Now()
	task.lastAt = time.Now()
	task.Files = []taskFile{{Name: "a.bin", Path: "a.bin", Status: "running", Size: 1 << 30, Done: 0}}
	task.markDirty()
	app.tasks.mu.Unlock()

	// 第一次必须推（!sentOnce）。
	app.tasks.flush()
	if got := countTaskEvents(sub); got != 1 {
		t.Fatalf("第一次 flush 应该推一次，got=%d", got)
	}
	// 没有变化：不该再推。
	app.tasks.flush()
	if got := countTaskEvents(sub); got != 0 {
		t.Fatalf("无变化时不该推，got=%d", got)
	}
	// 结构变化（新增文件）必须推。
	app.tasks.mu.Lock()
	task.Files = append(task.Files, taskFile{Name: "b.bin", Path: "b.bin", Status: "running", Size: 1 << 30})
	task.markDirty()
	app.tasks.mu.Unlock()
	app.tasks.flush()
	if got := countTaskEvents(sub); got != 1 {
		t.Fatalf("结构变化应该推，got=%d", got)
	}
	// 字节变化超过阈值必须推。
	app.tasks.mu.Lock()
	task.Files[0].Done = pushBytesThreshold + 1
	app.tasks.mu.Unlock()
	app.tasks.flush()
	if got := countTaskEvents(sub); got != 1 {
		t.Fatalf("字节变化超过阈值应该推，got=%d", got)
	}
	// 小于阈值不推。
	app.tasks.mu.Lock()
	task.Files[0].Done += 1
	app.tasks.mu.Unlock()
	app.tasks.flush()
	if got := countTaskEvents(sub); got != 0 {
		t.Fatalf("字节变化小于阈值不该推，got=%d", got)
	}
}
