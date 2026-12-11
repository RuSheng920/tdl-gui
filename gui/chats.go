// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/gotd/td/telegram"
	"go.uber.org/zap"

	"github.com/iyear/tdl/app/chat"
	"github.com/iyear/tdl/core/storage"
)

const (
	// chatCacheTTL 是对话列表缓存有效期。
	chatCacheTTL = 120 * time.Second
	// chatFetchTimeout 是拉一次对话列表的上限（大账号要多轮请求）。
	chatFetchTimeout = 90 * time.Second
	// defaultExportFilter 是导出时没给 filter 的默认表达式。
	// tdl 的过滤表达式语法里 "true" 表示「全部命中」，交给 expr 求值。
	defaultExportFilter = "true"
)

// chatTopic 是对话下的子话题（论坛分组）。
type chatTopic struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

// chatItem 是 /api/chats 返回的单个对话。
type chatItem struct {
	ID       int64       `json:"id"`
	Type     string      `json:"type"`
	Title    string      `json:"title"`
	Username string      `json:"username"`
	Topics   []chatTopic `json:"topics"`
}

// chatCache 缓存对话列表，120s 内不重复请求 Telegram。
type chatCache struct {
	mu    sync.RWMutex
	items []chatItem
	at    time.Time

	fetch sync.Mutex // 同一时刻只允许一个刷新
}

func (c *chatCache) get() ([]chatItem, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.items, c.at
}

func (c *chatCache) set(items []chatItem, at time.Time) {
	c.mu.Lock()
	c.items = items
	c.at = at
	c.mu.Unlock()
}

// invalidate 在换号/退出登录后清空缓存。
func (c *chatCache) invalidate() {
	c.mu.Lock()
	c.items = nil
	c.at = time.Time{}
	c.mu.Unlock()
}

// handleChats 处理 GET /api/chats?query=&limit=500&refresh=1。
func (a *App) handleChats(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("query"))

	limit := 500
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 2000 {
		limit = 2000
	}
	refresh := q.Get("refresh") == "1"

	c, kvd, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	items, at := a.chats.get()
	cached := !refresh && len(items) > 0 && time.Since(at) < chatCacheTTL

	if !cached {
		items, at, err = a.fetchChats(r.Context(), c, kvd)
		if err != nil {
			if len(items) == 0 {
				writeError(w, http.StatusBadGateway, fmt.Sprintf("获取对话列表失败：%v", err))
				return
			}
			// 刷新失败但有旧缓存：继续用旧的
			cached = true
		}
	}

	result := filterChats(items, query)
	if len(result) > limit {
		result = result[:limit]
	}
	if result == nil {
		result = []chatItem{}
	}

	updatedAt := ""
	if !at.IsZero() {
		updatedAt = at.Format(time.RFC3339)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"chats":     result,
		"cached":    cached,
		"updatedAt": updatedAt,
	})
}

// listDialogs 是 chat.ListDialogs 的间接层：测试里换成永远报错的 fake，
// 不用真的连 Telegram。
var listDialogs = chat.ListDialogs

// fetchChats 真的从 Telegram 拉一次对话列表（走 app/chat.ListDialogs）。
func (a *App) fetchChats(ctx context.Context, c *telegram.Client, kvd storage.Storage) ([]chatItem, time.Time, error) {
	a.chats.fetch.Lock()
	defer a.chats.fetch.Unlock()

	// 等锁期间别人可能已经刷新好了
	if items, at := a.chats.get(); len(items) > 0 && time.Since(at) < chatCacheTTL {
		return items, at, nil
	}

	fctx, cancel := context.WithTimeout(a.ctx, chatFetchTimeout)
	defer cancel()

	a.log.Info("开始拉取对话列表")
	start := time.Now()
	dialogs, err := listDialogs(fctx, c, kvd, "")
	if err != nil {
		// 刷新失败时把上一份缓存一并带回：handleChats 靠 len(items) > 0 决定
		// 是「502 报错」还是「继续用旧缓存」。这里原来返回 nil，调用方那个分支
		// 永远走不到，缓存回退等于死代码。
		stale, at := a.chats.get()
		return stale, at, err
	}

	items := make([]chatItem, 0, len(dialogs))
	for _, d := range dialogs {
		it := chatItem{
			ID:       d.ID,
			Type:     d.Type,
			Title:    d.VisibleName,
			Username: d.Username,
		}
		if len(d.Topics) > 0 {
			it.Topics = make([]chatTopic, 0, len(d.Topics))
			for _, t := range d.Topics {
				it.Topics = append(it.Topics, chatTopic{ID: t.ID, Title: t.Title})
			}
		}
		items = append(items, it)
	}

	at := time.Now()
	a.chats.set(items, at)
	a.log.Info("对话列表已更新", zap.Int("count", len(items)), zap.Duration("took", time.Since(start)))

	return items, at, nil
}

// filterChats 按关键词过滤（标题、用户名、ID 命中任意一个即可）。
func filterChats(items []chatItem, query string) []chatItem {
	if query == "" {
		return items
	}

	q := strings.ToLower(query)
	out := make([]chatItem, 0, len(items))
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Title), q) ||
			strings.Contains(strings.ToLower(it.Username), q) ||
			strings.Contains(strconv.FormatInt(it.ID, 10), q) {
			out = append(out, it)
		}
	}
	return out
}

// exportReq 是 POST /api/chats/export 的请求体。
type exportReq struct {
	Chat        string `json:"chat"`
	Type        string `json:"type"`
	Input       any    `json:"input"`
	Output      string `json:"output"`
	Filter      string `json:"filter"`
	WithContent bool   `json:"withContent"`
	Topic       int    `json:"topic"`
}

// handleChatsExport 处理 POST /api/chats/export，创建导出任务。
func (a *App) handleChatsExport(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req exportReq
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	c, kvd, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	// 导出类型（等价于 CLI 的 --type，默认 time）
	typ := chat.ExportTypeTime
	if strings.TrimSpace(req.Type) != "" {
		typ, err = chat.ParseExportType(strings.TrimSpace(req.Type))
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("导出类型不支持：%s（可用 time / id / last）", req.Type))
			return
		}
	}

	// input 语义与 CLI 一致：time/id 需要 [起始, 结束]，last 需要 [条数]
	input, err := parseExportInput(req.Input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch typ {
	case chat.ExportTypeTime, chat.ExportTypeId:
		switch len(input) {
		case 0:
			input = []int{0, maxInt}
		case 1:
			input = append(input, maxInt)
		}
		if len(input) != 2 {
			writeError(w, http.StatusBadRequest, "导出类型为 time/id 时需要两个数字（起始与结束）")
			return
		}
		if input[0] > input[1] {
			input[0], input[1] = input[1], input[0]
		}
	case chat.ExportTypeLast:
		if len(input) == 0 {
			input = []int{100}
		}
		if len(input) != 1 {
			writeError(w, http.StatusBadRequest, "导出类型为 last 时只需一个数字（条数）")
			return
		}
		if input[0] <= 0 {
			writeError(w, http.StatusBadRequest, "导出条数必须大于 0")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "导出类型不支持")
		return
	}

	filter := strings.TrimSpace(req.Filter)
	if filter == "" {
		filter = defaultExportFilter
	}
	if _, err := exprCompileBool(filter); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("过滤表达式不合法：%v", err))
		return
	}

	chatName := strings.TrimSpace(req.Chat)
	output := strings.TrimSpace(req.Output)
	if output == "" {
		output = filepath.Join(a.dataDir, "export", exportFileName(chatName))
	}
	if !filepath.IsAbs(output) {
		output = filepath.Join(a.dataDir, "export", output)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("创建导出目录失败：%v", err))
		return
	}

	opts := chat.ExportOptions{
		Type:        typ,
		Chat:        chatName,
		Thread:      req.Topic,
		Input:       input,
		Output:      output,
		Filter:      filter,
		WithContent: req.WithContent,
	}

	title := "导出 " + chatName
	if chatName == "" {
		title = "导出收藏夹"
	}

	t := a.tasks.create("export", title, filepath.Dir(output))
	// 写任务字段必须持锁：create() 已经放开锁，而 pump/flush 在另一个 goroutine
	// 上读 t.outFile / t.Files，submit() 还会 view() 拷贝整个结构体。
	a.tasks.setOutput(t.ID, output, []taskFile{{
		Name:   filepath.Base(output),
		Path:   output,
		Status: "running",
	}})

	a.tasks.submit(t, func(ctx context.Context) error {
		return chat.Export(ctx, c, kvd, opts)
	})

	writeJSON(w, http.StatusOK, map[string]string{"taskId": t.ID})
}

const maxInt = int(^uint(0) >> 1)

// parseExportInput 接受三种写法：数字、数字数组、逗号分隔字符串。
func parseExportInput(v any) ([]int, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case float64:
		return []int{int(t)}, nil
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil, nil
		}
		parts := strings.FieldsFunc(s, func(r rune) bool {
			return r == ',' || r == '，' || unicode.IsSpace(r)
		})
		out := make([]int, 0, len(parts))
		for _, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil, fmt.Errorf("input 里的 %q 不是整数", p)
			}
			out = append(out, n)
		}
		return out, nil
	case []any:
		out := make([]int, 0, len(t))
		for _, item := range t {
			f, ok := item.(float64)
			if !ok {
				return nil, fmt.Errorf("input 必须是整数数组")
			}
			out = append(out, int(f))
		}
		return out, nil
	}
	return nil, fmt.Errorf("input 格式不支持")
}

// exportFileName 生成默认导出文件名：<对话>_<时间戳>.json。
func exportFileName(chatName string) string {
	name := chatName
	if name == "" {
		name = "saved"
	}
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', ' ':
			return '_'
		}
		return r
	}, name)
	if len(name) > 60 {
		name = name[:60]
	}
	return fmt.Sprintf("%s_%s.json", name, time.Now().Format("20060102_150405"))
}

// exprCompileBool 校验 texpr 过滤表达式（与 CLI --filter 同一套语义）。
func exprCompileBool(filter string) (*vm.Program, error) {
	return expr.Compile(filter, expr.AsBool())
}
