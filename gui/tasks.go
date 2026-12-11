// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram/peers"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"github.com/iyear/tdl/app/dl"
	"github.com/iyear/tdl/app/up"
	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/uploader"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/tmessage"
)

const (
	// maxTasks 是内存里保留的任务上限（超出后先删最旧的已结束任务）。
	maxTasks = 200
	// maxTaskFiles 是单次回传给前端的文件条目上限。
	maxTaskFiles = 200
	// pushInterval 是 task 事件的节流间隔。
	pushInterval       = 200 * time.Millisecond
	pushBytesThreshold = 1 << 20   // 1 MiB：聚合字节数变化超过它才重推整份快照
	pushSpeedThreshold = 128 << 10 // 128 KiB/s：速度变化超过它才重推整份快照
	// speedIdleReset 是速度显示归零前的静默时间：进度回调有间隔，
	// 一两个 tick 没有增量不代表下载停了。
	speedIdleReset = 2 * time.Second
)

// 任务与文件的状态取值。前后端按字面量约定（SSE task 事件的 status 字段），
// 所以这些是接口的一部分，改动等于改协议。
const (
	statusQueued   = "queued"
	statusRunning  = "running"
	statusDone     = "done"
	statusError    = "error"
	statusCanceled = "canceled"
)

// taskFile 是任务里的单个文件。
type taskFile struct {
	Name string `json:"name"`
	// Path 是这个文件在磁盘上的完整路径：下载/上传是 Dir+Name，导出是输出文件。
	// 前端拿它做预览和「打开所在目录」。契约里没有单文件 speed（速度只在任务级给）。
	Path   string `json:"path"`
	Status string `json:"status"`
	Size   int64  `json:"size"`
	Done   int64  `json:"done"`
	Err    string `json:"err,omitempty"`
}

// Task 是 /api/tasks 与 SSE task 事件的载荷。
//
// 未导出字段是运行时状态，encoding/json 会自动跳过。
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	Dir        string     `json:"dir"`
	CreatedAt  string     `json:"createdAt"`
	FinishedAt string     `json:"finishedAt"`
	ItemsTotal int        `json:"itemsTotal"`
	ItemsDone  int        `json:"itemsDone"`
	TotalBytes int64      `json:"totalBytes"`
	DoneBytes  int64      `json:"doneBytes"`
	Speed      int64      `json:"speed"`
	ETASec     int64      `json:"etaSec"`
	Files      []taskFile `json:"files"`
	Resumed    bool       `json:"resumed,omitempty"`

	run       func(context.Context) error
	cancel    context.CancelFunc
	startedAt time.Time
	lastDone  int64
	lastAt    time.Time
	speedAt   time.Time // 最近一次算出正速度的时刻，用来平滑显示
	dirty     bool
	outFile   string // export 任务用：轮询输出文件大小

	// cancelRequested 记录「用户点过取消」这个意图（cancel() 在 m.mu 下写入）。
	// exec 收尾时以它为准，不再只看 ctx.Err()：取消和任务自然结束可能撞在同一瞬间。
	cancelRequested bool

	// 合并推送用：上一次广播出去的聚合数字，以及是否广播过。
	sentOnce  bool
	sentDone  int64
	sentSpeed int64
}

// absDiff 返回两个 int64 差的绝对值（flush 判断「变化够不够大」用）。
func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

// view 返回可安全序列化的快照（files 截断到最近 maxTaskFiles 条）。
func (t *Task) view() Task {
	cp := *t
	cp.Files = append([]taskFile(nil), t.Files...)
	if len(cp.Files) > maxTaskFiles {
		cp.Files = cp.Files[len(cp.Files)-maxTaskFiles:]
	}
	return cp
}

func (t *Task) markDirty() {
	t.dirty = true
}

// taskManager 管理 download/upload/export 三类任务。
//
// 关于并发：tdl 的线程数/并发数/连接池大小都从 viper（全局单例）读，
// 同一个进程里同时跑两个下载会互相覆盖这些参数，甚至共用全局状态。
// 因此这里对**同类任务**串行化：同一 kind 同时只跑 1 个，其余排队。
// 不同 kind 之间互不影响（各自读自己那一次启动前写入的 viper 值）。
type taskManager struct {
	app *App
	log *zap.Logger

	mu      sync.Mutex
	order   []string
	tasks   map[string]*Task
	running map[string]bool
}

func newTaskManager(a *App) *taskManager {
	return &taskManager{
		app:     a,
		log:     a.log.Named("tasks"),
		tasks:   make(map[string]*Task),
		running: make(map[string]bool),
	}
}

func newTaskID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func nowRFC3339() string {
	return time.Now().Format(time.RFC3339)
}

// create 建一个排队中的任务。
func (m *taskManager) create(kind, title, dir string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()

	t := &Task{
		ID:        newTaskID(),
		Kind:      kind,
		Title:     title,
		Status:    statusQueued,
		Dir:       dir,
		CreatedAt: nowRFC3339(),
		Files:     []taskFile{},
	}

	m.tasks[t.ID] = t
	m.order = append(m.order, t.ID)
	m.trimLocked()

	return t
}

// trimLocked 保证任务数不超过 maxTasks：优先删最旧的已结束任务。
func (m *taskManager) trimLocked() {
	for len(m.order) > maxTasks {
		removed := false
		for i, id := range m.order {
			t := m.tasks[id]
			if t == nil {
				m.order = append(m.order[:i], m.order[i+1:]...)
				removed = true
				break
			}
			if t.Status == statusDone || t.Status == statusError || t.Status == statusCanceled {
				delete(m.tasks, id)
				m.order = append(m.order[:i], m.order[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			return
		}
	}
}

// submit 把任务放进队列并立刻回一份 queued 快照。
func (m *taskManager) submit(t *Task, run func(context.Context) error) {
	m.mu.Lock()
	t.run = run
	kind := t.Kind
	snap := t.view()
	m.mu.Unlock()

	m.app.hub.broadcast("task", snap)
	m.schedule(kind)
}

// schedule 在同类任务空闲时启动队列里最早的一个。
func (m *taskManager) schedule(kind string) {
	m.mu.Lock()
	if m.running[kind] {
		m.mu.Unlock()
		return
	}

	var next *Task
	for _, id := range m.order {
		t := m.tasks[id]
		if t != nil && t.Kind == kind && t.Status == statusQueued {
			next = t
			break
		}
	}
	if next == nil {
		m.mu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(m.app.ctx)
	next.Status = statusRunning
	next.startedAt = time.Now()
	next.lastAt = time.Now()
	next.lastDone = 0
	next.cancel = cancel
	m.running[kind] = true
	snap := next.view()
	m.mu.Unlock()

	m.app.hub.broadcast("task", snap)
	go m.exec(ctx, next)
}

// exec 跑一个任务，结束后更新状态并调度下一个。
func (m *taskManager) exec(ctx context.Context, t *Task) {
	m.mu.Lock()
	run := t.run
	m.mu.Unlock()

	var err error
	if run != nil {
		err = func() (rerr error) {
			defer func() {
				if rec := recover(); rec != nil {
					rerr = fmt.Errorf("内部错误: %v", rec)
				}
			}()
			return run(ctx)
		}()
	}

	m.mu.Lock()
	cancel := t.cancel
	t.cancel = nil
	t.run = nil
	t.FinishedAt = nowRFC3339()
	t.Speed = 0
	t.ETASec = 0

	status := ""
	switch {
	case t.cancelRequested:
		// 以「用户点过取消」这个意图为准：取消和 run() 返回可能撞在同一瞬间
		// （文件其实已经全部下完），只看 ctx.Err() 会把这个任务报成 canceled，
		// 而数字还是旧的那一份。意图由 cancel() 在同一把锁里记下，这里不会漏。
		t.Status = statusCanceled
		t.Error = ""
		status = statusCanceled
	case ctx.Err() != nil:
		// 没有取消意图但 ctx 已死（进程退出、Restart）：同样按取消收尾。
		t.Status = statusCanceled
		t.Error = ""
		status = statusCanceled
	case err != nil:
		t.Status = statusError
		t.Error = err.Error()
		status = statusError
	default:
		t.Status = statusDone
		t.Error = ""
		status = statusDone
		// 全部标记完成，避免有文件停在 running
		for i := range t.Files {
			if t.Files[i].Status == statusRunning {
				t.Files[i].Status = statusDone
				t.Files[i].Done = t.Files[i].Size
			}
		}
	}
	if t.Status == statusDone || t.Status == statusCanceled {
		// flush() 只汇总 running 的任务，收尾这一次必须自己把数字补齐，
		// 否则 doneBytes 会永远停在「最后一个文件之前」，进度条到不了 100%。
		// canceled 以前不重算，取消那一刻的字节数会一直留在界面上。
		//
		// ItemsDone 只能数真实落盘的文件行（status == statusDone），绝不能直接写成
		// ItemsTotal：勾选 10 条消息、其中 2 条被下载器跳过（没有可下载的媒体、
		// 被 include/exclude 过滤、消息已删除），任务照样「成功结束」——
		// 把跳过/失败的消息算成完成，就是在跟界面谎报「10/10」。
		var total, done int64
		var itemsDone int
		for i := range t.Files {
			total += t.Files[i].Size
			done += t.Files[i].Done
			if t.Files[i].Status == statusDone {
				itemsDone++
			}
		}
		t.TotalBytes = total
		t.DoneBytes = done
		if n := len(t.Files); n > t.ItemsTotal {
			t.ItemsTotal = n
		}
		t.ItemsDone = itemsDone
		t.Speed = 0
	}
	snap := t.view()
	m.running[t.Kind] = false
	kind := t.Kind
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if status == statusError {
		m.log.Warn("任务失败", zap.String("kind", kind), zap.String("id", t.ID), zap.Error(err))
	}

	m.app.hub.broadcast("task", snap)
	switch status {
	case statusDone:
		m.app.hub.broadcast("toast", toast{Kind: "success", Msg: fmt.Sprintf("%s完成：%s", kindLabel(kind), t.Title)})
	case statusError:
		// 多文件失败时错误可能很长，toast 只放摘要，完整内容在任务详情里。
		// 注意 Kind 走的是 toast 的词汇（success/error/info），和任务状态
		// （statusError）是两套词，只是字面量刚好一样，别当成同一个常量用。
		m.app.hub.broadcast("toast", toast{Kind: "error", Msg: fmt.Sprintf("%s失败：%s", kindLabel(kind), truncateRunes(snap.Error, 160))})
	}

	m.schedule(kind)
}

// truncateRunes 按字符截断，避免把多字节字符切坏。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func kindLabel(kind string) string {
	switch kind {
	case "download":
		return "下载"
	case "upload":
		return "上传"
	case "export":
		return "导出"
	}
	return "任务"
}

// list 返回按创建顺序排列的任务快照（新的在后面）。
func (m *taskManager) list() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]Task, 0, len(m.order))
	for _, id := range m.order {
		if t := m.tasks[id]; t != nil {
			out = append(out, t.view())
		}
	}
	return out
}

// cancel 取消排队中或运行中的任务。
func (m *taskManager) cancel(id string) error {
	m.mu.Lock()
	t := m.tasks[id]
	if t == nil {
		m.mu.Unlock()
		return fmt.Errorf("任务不存在")
	}

	var kind string
	switch t.Status {
	case statusQueued:
		t.Status = statusCanceled
		t.FinishedAt = nowRFC3339()
		t.run = nil
		kind = t.Kind
	case statusRunning:
		// 记下取消意图：exec 收尾时以它为准，不再只看 ctx.Err()。
		t.cancelRequested = true
		if t.cancel != nil {
			t.cancel()
		}
		kind = t.Kind
	default:
		m.mu.Unlock()
		return fmt.Errorf("任务已结束，无法取消")
	}
	snap := t.view()
	m.mu.Unlock()

	m.app.hub.broadcast("task", snap)
	if kind != "" {
		m.schedule(kind)
	}
	return nil
}

// remove 从列表里删掉一个已结束的任务。
func (m *taskManager) remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t := m.tasks[id]
	if t == nil {
		return fmt.Errorf("任务不存在")
	}
	if t.Status == statusRunning || t.Status == statusQueued {
		return fmt.Errorf("任务还在进行中，请先取消")
	}

	delete(m.tasks, id)
	for i, v := range m.order {
		if v == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	return nil
}

// pump 是 task 事件的节流推送循环：每 200ms 把变化中的任务推一次。
func (m *taskManager) pump(ctx context.Context) {
	ticker := time.NewTicker(pushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.flush()
		}
	}
}

func (m *taskManager) flush() {
	now := time.Now()

	m.mu.Lock()
	var snaps []Task
	for _, id := range m.order {
		t := m.tasks[id]
		if t == nil || t.Status != statusRunning {
			continue
		}

		// 汇总字节数
		var total, done int64
		for i := range t.Files {
			total += t.Files[i].Size
			done += t.Files[i].Done
		}
		t.TotalBytes = total
		t.DoneBytes = done

		// 瞬时速度：两次 tick 之间的增量。
		//
		// 进度回调不是每个 tick 都有（下载器按 chunk 报进度，tick 是 200ms），
		// 所以某些 tick 的增量会是 0。直接把速度写成 0 会让界面在
		// "5 MB/s" 和 "0 B/s" 之间反复横跳，这里保留最近一次正速度，
		// 直到确实停了 speedIdleReset 才归零。
		if !t.lastAt.IsZero() {
			// 采样窗口下限：flush 被连续调用（测试里手动连调、或 ticker 因
			// 调度抖动提前触发）时，1 字节的增量除以几微秒会算出几十 MB/s
			// 的假速度，把 pushSpeedThreshold 顶穿，让「小于阈值不推」失效。
			// 窗口不足 pushInterval 时不重算速度、沿用上一次的值：正常 ticker
			// 每 pushInterval 才唤醒一次，速度显示最多滞后一个 tick，
			// 好过在界面上跳出一个假数字。
			if dt := now.Sub(t.lastAt).Seconds(); dt >= pushInterval.Seconds() {
				delta := done - t.lastDone
				if delta < 0 {
					delta = 0
				}
				switch {
				case delta > 0:
					t.Speed = int64(float64(delta) / dt)
					t.speedAt = now
				case now.Sub(t.speedAt) > speedIdleReset:
					t.Speed = 0
				}
			}
			if t.Speed > 0 && total > done {
				t.ETASec = int64(float64(total-done) / float64(t.Speed))
			} else {
				t.ETASec = 0
			}
		}
		t.lastAt = now
		t.lastDone = done

		// export 没有进度回调，用输出文件大小兜底
		if t.Kind == "export" && t.outFile != "" {
			if st, err := os.Stat(t.outFile); err == nil {
				t.TotalBytes = st.Size()
				t.DoneBytes = st.Size()
				if len(t.Files) > 0 {
					t.Files[0].Size = st.Size()
					t.Files[0].Done = st.Size()
				}
			}
		}

		// 合并推送：只有结构变了（dirty：新增文件、文件状态/错误变化）或聚合数字
		// 相对上一次广播变化超过阈值，才重新编码整份快照并推给每个订阅者。
		// 原来每个 tick（200ms）都把最多 200 行文件编码一遍并推给所有连接，
		// 16 线程下载就是每秒 ~5 次大编码，慢的标签页还会因为 128 槽缓冲丢事件。
		//
		// 速度在 0 与非 0 之间切换时必须推：界面靠它显示「还在跑/停了」，
		// 这个变化量远小于阈值。
		zeroCross := (t.Speed > 0) != (t.sentSpeed > 0)
		if t.dirty || !t.sentOnce || zeroCross ||
			absDiff(t.DoneBytes, t.sentDone) > pushBytesThreshold ||
			absDiff(t.Speed, t.sentSpeed) > pushSpeedThreshold {
			t.dirty = false
			t.sentOnce = true
			t.sentDone = t.DoneBytes
			t.sentSpeed = t.Speed
			snaps = append(snaps, t.view())
		}
	}
	m.mu.Unlock()

	for _, s := range snaps {
		m.app.hub.broadcast("task", s)
	}
}

// setResumed 在锁内写任务的续传标记。
//
// HTTP 处理函数在 create() 之后不能再直接写任务字段：pump/flush 在另一个
// goroutine 上读同一个 *Task，submit() 还会 view() 拷贝整个结构体（含 Files 切片），
// 不加锁的写就是数据竞争——go vet 查不出来，go test -race 会。
func (m *taskManager) setResumed(id string, v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if t := m.tasks[id]; t != nil {
		t.Resumed = v
	}
}

// setOutput 在锁内写 export 任务的输出文件与文件行（原因同 setResumed）。
func (m *taskManager) setOutput(id, outFile string, files []taskFile) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if t := m.tasks[id]; t != nil {
		t.outFile = outFile
		t.Files = files
	}
}

// handleTasks 处理 GET /api/tasks。
func (a *App) handleTasks(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": a.tasks.list()})
}

// handleTaskAction 处理 /api/tasks/{id}/cancel 与 /api/tasks/{id}/remove。
func (a *App) handleTaskAction(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}

	id, action := parts[0], parts[1]
	switch action {
	case "cancel":
		if err := a.tasks.cancel(id); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	case "remove":
		if err := a.tasks.remove(id); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	default:
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// downloadProgress 把 downloader 的进度回调转成任务快照。
//
// 所有状态都由 taskManager 的互斥锁保护：progress 回调是并发调用的
// （下载线程池），只有一把锁就不会出现锁序问题。
type downloadProgress struct {
	m   *taskManager
	t   *Task
	idx map[downloader.Elem]int
}

func (p *downloadProgress) OnAdd(elem downloader.Elem) {
	name, size := downloadElemInfo(elem)

	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	if p.idx == nil {
		p.idx = make(map[downloader.Elem]int)
	}
	p.idx[elem] = len(p.t.Files)
	f := taskFile{
		Name:   name,
		Path:   filepath.Join(p.t.Dir, name),
		Status: statusRunning,
		Size:   size,
	}
	// 断点续传：.tmp 里已有的字节直接算进进度，否则界面会从 0 开始显示，
	// 看起来像「又重下了一遍」。
	if r, ok := elem.(downloader.Resumer); ok {
		if off := r.ResumeOffset(); off > 0 && off < size {
			f.Done = off
		}
	}
	p.t.Files = append(p.t.Files, f)
	// ResumeHook 续传时已经给出总数；这里按实际文件数取大值，
	// 既不会覆盖续传拿到的总数，也不会像原来那样把总数永远卡在 1。
	if n := len(p.t.Files); n > p.t.ItemsTotal {
		p.t.ItemsTotal = n
	}
	p.t.markDirty()
}

func (p *downloadProgress) OnDownload(elem downloader.Elem, state downloader.ProgressState) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	i, ok := p.idx[elem]
	if !ok || i >= len(p.t.Files) {
		return
	}
	p.t.Files[i].Done = state.Downloaded
	if state.Total > 0 {
		p.t.Files[i].Size = state.Total
	}
	// 这里故意不 markDirty：纯字节变化由 flush 的阈值（pushBytesThreshold）管，
	// 每个 chunk 都标脏就等于没做合并推送。
}

func (p *downloadProgress) OnDone(elem downloader.Elem, err error) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	i, ok := p.idx[elem]
	if !ok || i >= len(p.t.Files) {
		return
	}

	f := &p.t.Files[i]
	if err != nil {
		f.Status = statusError
		f.Err = err.Error()
	} else {
		f.Status = statusDone
		if f.Size > 0 {
			f.Done = f.Size
		}
		// 只有真正落盘的文件才算完成：失败的文件不能计入 ItemsDone。
		p.t.ItemsDone++
	}
	p.t.markDirty()
}

// downloadElemInfo 取文件名与大小：iterElem 有导出方法 Name()，
// 兜底用 *os.File 的名字去掉 .tmp。
func downloadElemInfo(elem downloader.Elem) (string, int64) {
	name := ""
	if n, ok := elem.(interface{ Name() string }); ok {
		name = n.Name()
	}
	if name == "" {
		if f, ok := elem.To().(*os.File); ok {
			name = strings.TrimSuffix(filepath.Base(f.Name()), ".tmp")
		}
	}

	var size int64
	if f := elem.File(); f != nil {
		size = f.Size()
	}
	return name, size
}

// uploadProgress 把 uploader 的进度回调转成任务快照。
type uploadProgress struct {
	m   *taskManager
	t   *Task
	idx map[uploader.Elem]int
}

func (p *uploadProgress) OnAdd(elem uploader.Elem) {
	name := ""
	var size int64
	if f := elem.File(); f != nil {
		name = f.Name()
		size = f.Size()
	}

	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	if p.idx == nil {
		p.idx = make(map[uploader.Elem]int)
	}
	p.idx[elem] = len(p.t.Files)
	p.t.Files = append(p.t.Files, taskFile{
		Name:   name,
		Path:   filepath.Join(p.t.Dir, name),
		Status: statusRunning,
		Size:   size,
	})
	// 与下载侧一致：按实际文件数取大值。原来写成 `if ItemsTotal == 0 { ItemsTotal++ }`
	// 会把上传任务的条目数永远卡在 1（exec 收尾的 len(Files) 取大值只在外来多余时救得回来）。
	if n := len(p.t.Files); n > p.t.ItemsTotal {
		p.t.ItemsTotal = n
	}
	p.t.markDirty()
}

func (p *uploadProgress) OnUpload(elem uploader.Elem, state uploader.ProgressState) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	i, ok := p.idx[elem]
	if !ok || i >= len(p.t.Files) {
		return
	}
	p.t.Files[i].Done = state.Uploaded
	if state.Total > 0 {
		p.t.Files[i].Size = state.Total
	}
	// 同下载侧：纯字节变化交给 flush 的阈值，不标脏。
}

func (p *uploadProgress) OnDone(elem uploader.Elem, err error) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()

	i, ok := p.idx[elem]
	if !ok || i >= len(p.t.Files) {
		return
	}

	f := &p.t.Files[i]
	if err != nil {
		f.Status = statusError
		f.Err = err.Error()
	} else {
		f.Status = statusDone
		if f.Size > 0 {
			f.Done = f.Size
		}
		// 只有真正传成功的文件才算完成。
		p.t.ItemsDone++
	}
	p.t.markDirty()
}

// chatPick 是「某个会话里勾选的若干条消息」。
//
// Chat 可以是 ID、@username 或链接；IDs 是消息 ID（同一会话）。
type chatPick struct {
	Chat string `json:"chat"`
	IDs  []int  `json:"ids"`
}

// downloadReq 是 POST /api/download 的请求体。
type downloadReq struct {
	URLs       []string   `json:"urls"`
	Files      []string   `json:"files"`
	Chats      []chatPick `json:"chats"`
	Dir        string     `json:"dir"`
	Include    []string   `json:"include"`
	Exclude    []string   `json:"exclude"`
	SkipSame   bool       `json:"skipSame"`
	RewriteExt bool       `json:"rewriteExt"`
	Group      bool       `json:"group"`
	Desc       bool       `json:"desc"`
	Takeout    bool       `json:"takeout"`
	Threads    int        `json:"threads"`
	Limit      int        `json:"limit"`
	Template   string     `json:"template"`
}

// handleDownload 处理 POST /api/download。
func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// 先判登录：未登录时给 401，前端好直接弹登录框，
	// 否则用户会先看到"请填写链接"这种莫名其妙的提示
	c, kvd, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	var req downloadReq
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	urls := cleanList(req.URLs)
	files := cleanList(req.Files)
	if len(urls) == 0 && len(files) == 0 && countPickedIDs(req.Chats) == 0 {
		writeError(w, http.StatusBadRequest, "请至少填写一个链接、导出文件，或在会话里勾选要下载的文件")
		return
	}

	// 从会话里勾选的文件：直接把「会话 + 消息 ID」交给下载器，不需要拼 t.me 链接。
	var pickedDialogs [][]*tmessage.Dialog
	if countPickedIDs(req.Chats) > 0 {
		manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(c.API())
		for _, pick := range req.Chats {
			ids := cleanIDs(pick.IDs)
			if len(ids) == 0 {
				continue
			}
			name := strings.TrimSpace(pick.Chat)
			if name == "" {
				writeError(w, http.StatusBadRequest, "勾选的文件缺少会话")
				return
			}
			peer, err := tutil.GetInputPeer(r.Context(), manager, name)
			if err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("会话 %s 不可用：%v", name, err))
				return
			}
			pickedDialogs = append(pickedDialogs, []*tmessage.Dialog{{
				Peer:     peer.InputPeer(),
				Messages: ids,
			}})
		}
	}

	cfg := a.store.get()

	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		dir = cfg.DownloadDir
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(cfg.DownloadDir, dir)
	}
	if dir == "" {
		writeError(w, http.StatusBadRequest, "还没有设置下载目录，请先到「设置」里选一个")
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("创建下载目录失败：%v", err))
		return
	}

	if req.Threads < 0 || req.Threads > 16 {
		writeError(w, http.StatusBadRequest, "线程数必须在 0-16 之间（0 表示用设置里的值）")
		return
	}
	if req.Limit < 0 || req.Limit > 16 {
		writeError(w, http.StatusBadRequest, "并发任务数必须在 0-16 之间（0 表示用设置里的值）")
		return
	}

	tpl := strings.TrimSpace(req.Template)
	if tpl == "" {
		tpl = cfg.Template
	}
	if _, err := compileTemplate(tpl); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("文件名模板不合法：%v", err))
		return
	}

	opts := dl.Options{
		Dir:        dir,
		RewriteExt: req.RewriteExt,
		SkipSame:   req.SkipSame,
		Template:   tpl,
		URLs:       urls,
		Files:      files,
		Dialogs:    pickedDialogs,
		Include:    cleanList(req.Include),
		Exclude:    cleanList(req.Exclude),
		Desc:       req.Desc,
		Takeout:    req.Takeout,
		Group:      req.Group,
		// GUI 默认续传：同一批链接再点一次不会从头覆盖
		Continue: true,
	}

	title := "下载 " + shortTitle(urls, files)
	if len(urls) == 0 && len(files) == 0 {
		title = fmt.Sprintf("下载 %d 个文件", countPickedIDs(req.Chats))
	}

	t := a.tasks.create("download", title, dir)
	// 新建任务默认不是续传；真续传时下面的 ResumeHook 会把它改成 true。
	// 必须走 setResumed：create 已经放开锁，pump/flush 在另一个 goroutine 上读同一个 *Task。
	a.tasks.setResumed(t.ID, false)

	progress := &downloadProgress{m: a.tasks, t: t}
	opts.Progress = progress
	opts.ResumeHook = func(finished, total int) {
		a.tasks.mu.Lock()
		defer a.tasks.mu.Unlock()

		t.ItemsDone = finished
		if total > 0 {
			t.ItemsTotal = total
		}
		t.Resumed = finished > 0
		t.markDirty()
	}

	a.tasks.submit(t, func(ctx context.Context) error {
		// viper 是全局单例，这里在任务真正开跑前写入本次参数；
		// 同类任务串行执行，所以不会被另一个下载任务覆盖。
		threads, limit := req.Threads, req.Limit
		if threads == 0 {
			threads = cfg.Threads
		}
		if limit == 0 {
			limit = cfg.Limit
		}
		viper.Set(consts.FlagThreads, threads)
		viper.Set(consts.FlagLimit, limit)
		viper.Set(consts.FlagPoolSize, cfg.PoolSize)
		viper.Set(consts.FlagDlTemplate, tpl)

		return dl.Run(logctx.Named(ctx, "dl"), c, kvd, opts)
	})

	writeJSON(w, http.StatusOK, map[string]string{"taskId": t.ID})
}

// uploadReq 是 POST /api/upload 的请求体。
type uploadReq struct {
	Chat    string   `json:"chat"`
	Thread  int      `json:"thread"`
	Paths   []string `json:"paths"`
	Caption string   `json:"caption"`
	Photo   bool     `json:"photo"`
	Remove  bool     `json:"remove"`
}

// handleUpload 处理 POST /api/upload。
func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// 同下载：先判登录，避免未登录时先报"请选择文件"
	c, kvd, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	var req uploadReq
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	paths := cleanList(req.Paths)
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "请选择要上传的文件或目录")
		return
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("路径不存在：%s", p))
			return
		}
	}

	chatName := strings.TrimSpace(req.Chat)
	if chatName == "" {
		writeError(w, http.StatusBadRequest, "请选择上传目标对话")
		return
	}

	opts := up.Options{
		Chat:    chatName,
		Thread:  req.Thread,
		Paths:   paths,
		Caption: req.Caption,
		Photo:   req.Photo,
		Remove:  req.Remove,
	}

	title := fmt.Sprintf("上传 %d 项到 %s", len(paths), chatName)

	t := a.tasks.create("upload", title, filepath.Dir(paths[0]))
	progress := &uploadProgress{m: a.tasks, t: t}
	opts.Progress = progress

	a.tasks.submit(t, func(ctx context.Context) error {
		cfg := a.store.get()
		viper.Set(consts.FlagThreads, cfg.Threads)
		viper.Set(consts.FlagLimit, cfg.Limit)
		viper.Set(consts.FlagPoolSize, cfg.PoolSize)

		return up.Run(logctx.Named(ctx, "up"), c, kvd, opts)
	})

	writeJSON(w, http.StatusOK, map[string]string{"taskId": t.ID})
}

// cleanList 去掉空白项与重复项。
func cleanList(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// shortTitle 给任务起个短标题：单条链接显示链接，多条显示 "N 个链接"。
func shortTitle(urls, files []string) string {
	switch {
	case len(urls) == 1 && len(files) == 0:
		return urls[0]
	case len(urls) > 0 && len(files) == 0:
		return fmt.Sprintf("%d 个链接", len(urls))
	case len(files) == 1 && len(urls) == 0:
		return filepath.Base(files[0])
	case len(files) > 0 && len(urls) == 0:
		return fmt.Sprintf("%d 个导出文件", len(files))
	}
	return fmt.Sprintf("%d 个链接 + %d 个导出文件", len(urls), len(files))
}

// countPickedIDs 统计勾选的消息条数（已去重，用于快速判断有没有选东西）。
func countPickedIDs(picks []chatPick) int {
	n := 0
	for _, p := range picks {
		n += len(cleanIDs(p.IDs))
	}
	return n
}

// cleanIDs 去掉 0/负数与重复的消息 ID，保持原顺序。
func cleanIDs(ids []int) []int {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
