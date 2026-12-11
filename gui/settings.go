// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/iyear/tdl/core/util/netutil"
	"github.com/iyear/tdl/pkg/tplfunc"
)

// Config 对应 /api/config 与 <dataDir>/gui.json 的全部字段。
//
// 这里没有 CloseToTray：以前有，但它是个空开关——整个 Go 树里没有任何托盘实现
// （grep tray / Shell_NotifyIcon / systray 只命中这个字段自己），
// 前端却拿它决定「关窗前要不要二次确认」。留着只会让人以为有后台驻留能力。
// 老 gui.json 里的 closeToTray 会被 store 原样保留（见 newStore/update 的
// map[string]json.RawMessage 合并），不需要迁移。
type Config struct {
	DownloadDir string `json:"downloadDir"`
	Proxy       string `json:"proxy"`
	Threads     int    `json:"threads"`
	Limit       int    `json:"limit"`
	PoolSize    int    `json:"poolSize"`
	Namespace   string `json:"namespace"`
	Template    string `json:"template"`
	Language    string `json:"language"`
	Theme       string `json:"theme"`
}

const defaultTemplate = `{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}`

func defaultConfig() Config {
	return Config{
		DownloadDir: defaultDownloadDir(),
		Proxy:       "",
		Threads:     4,
		Limit:       2,
		PoolSize:    8,
		Namespace:   "default",
		Template:    defaultTemplate,
		Language:    "zh-CN",
		Theme:       "dark",
	}
}

func defaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "downloads"
	}
	return filepath.Join(home, "Downloads", "tdl")
}

// store 管理 <dataDir>/gui.json。
//
// 内部用 map[string]json.RawMessage 当唯一事实来源：这样 PUT 可以只带要改的
// 字段，写回时也不会丢掉旧版本写进去的未知字段。
type store struct {
	mu   sync.RWMutex
	path string
	raw  map[string]json.RawMessage
	cfg  Config
}

func newStore(path string) (*store, error) {
	s := &store{path: path, raw: map[string]json.RawMessage{}, cfg: defaultConfig()}

	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err = json.Unmarshal(b, &s.raw); err != nil {
			// 文件损坏：不要覆盖用户数据，先挪到 .bad 再按默认值启动
			_ = os.Rename(path, path+".bad")
			s.raw = map[string]json.RawMessage{}
			err = nil
		}
	case os.IsNotExist(err):
		err = nil
	}
	if err != nil {
		return nil, err
	}

	if err = s.decode(); err != nil {
		return nil, err
	}

	return s, nil
}

// decode 把 raw 应用到一个默认值之上，缺字段就用默认值。
func (s *store) decode() error {
	cfg := defaultConfig()

	// 先解成 map 再逐字段覆盖，未知字段原样留在 raw 里
	tmp, err := json.Marshal(s.raw)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(tmp, &cfg); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}

	if err = validateConfig(cfg); err != nil {
		return err
	}
	s.cfg = cfg
	return nil
}

func (s *store) get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// update 合并补丁字段、校验、落盘。返回新的完整配置。
func (s *store) update(patch map[string]json.RawMessage) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := make(map[string]json.RawMessage, len(s.raw)+len(patch))
	for k, v := range s.raw {
		next[k] = v
	}
	for k, v := range patch {
		next[k] = v
	}

	// 用 next 解出完整配置（未知字段忽略）
	cfg := defaultConfig()
	tmp, err := json.Marshal(next)
	if err != nil {
		return Config{}, err
	}
	if err = json.Unmarshal(tmp, &cfg); err != nil {
		return Config{}, fmt.Errorf("配置字段类型不对: %w", err)
	}
	if err = validateConfig(cfg); err != nil {
		return Config{}, err
	}

	if err = os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return Config{}, fmt.Errorf("创建配置目录失败: %w", err)
	}

	tmpPath := s.path + ".tmp"
	if err = os.WriteFile(tmpPath, mustIndentJSON(next), 0o600); err != nil {
		return Config{}, fmt.Errorf("写配置文件失败: %w", err)
	}
	if err = os.Rename(tmpPath, s.path); err != nil {
		return Config{}, fmt.Errorf("保存配置文件失败: %w", err)
	}

	s.raw = next
	s.cfg = cfg
	return cfg, nil
}

func mustIndentJSON(v any) []byte {
	b, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return []byte("{}")
	}
	return append(b, '\n')
}

func validateConfig(cfg Config) error {
	if strings.TrimSpace(cfg.DownloadDir) == "" {
		return fmt.Errorf("下载目录不能为空")
	}
	if cfg.Threads < 1 || cfg.Threads > 16 {
		return fmt.Errorf("下载线程数必须在 1-16 之间")
	}
	if cfg.Limit < 1 || cfg.Limit > 16 {
		return fmt.Errorf("并发任务数必须在 1-16 之间")
	}
	if cfg.PoolSize < 1 || cfg.PoolSize > 64 {
		return fmt.Errorf("连接池大小必须在 1-64 之间")
	}
	if strings.TrimSpace(cfg.Namespace) == "" {
		return fmt.Errorf("namespace 不能为空")
	}
	if strings.ContainsAny(cfg.Namespace, `/\`) {
		return fmt.Errorf("namespace 不能包含路径分隔符")
	}
	if cfg.Template == "" {
		return fmt.Errorf("文件名模板不能为空")
	}
	if cfg.Proxy != "" {
		if _, err := netutil.NewProxy(cfg.Proxy); err != nil {
			return fmt.Errorf("代理地址不合法: %v", err)
		}
	}
	if _, err := compileTemplate(cfg.Template); err != nil {
		return fmt.Errorf("文件名模板不合法: %v", err)
	}
	switch cfg.Language {
	case "zh-CN", "en-US":
	default:
		return fmt.Errorf("不支持的语言: %s", cfg.Language)
	}
	switch cfg.Theme {
	case "dark", "light", "system":
	default:
		return fmt.Errorf("不支持的主题: %s", cfg.Theme)
	}
	return nil
}

// handleConfig 处理 GET/PUT /api/config。
func (a *App) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, a.store.get())
	case http.MethodPut:
		patch := map[string]json.RawMessage{}
		if err := decodeBody(r, &patch); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		old := a.store.get()
		cfg, err := a.store.update(patch)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		a.applyConfig(old, cfg)
		a.emitState()
		writeJSON(w, http.StatusOK, cfg)
	default:
		writeError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

// applyConfig 把新配置同步到进程内的全局状态。
func (a *App) applyConfig(old, cfg Config) {
	a.setViper(cfg)

	// 代理和 namespace 只在建客户端时读取，改了必须重连
	if old.Proxy != cfg.Proxy || old.Namespace != cfg.Namespace {
		a.sess.Restart()
	}
}

// templateSample 与 app/dl 内部的 fileTemplate 字段完全一致。
//
// app/dl 里那个结构体没有导出，这里用一份同构的样本来试渲染，
// 以便在设置页就把 "{{ .Bad }}" 这类字段名写错的模板拦下来。
type templateSample struct {
	DialogID     int64
	MessageID    int
	MessageDate  int64
	FileName     string
	FileCaption  string
	FileSize     string
	DownloadDate int64
}

// compileTemplate 校验下载文件名模板：先按 app/dl 的方式解析，再用样例渲染一次。
func compileTemplate(tpl string) (*template.Template, error) {
	t, err := template.New("dl").
		Funcs(tplfunc.FuncMap(tplfunc.All...)).
		Parse(tpl)
	if err != nil {
		return nil, err
	}

	buf := &bytes.Buffer{}
	sample := &templateSample{
		DialogID:     -1001234567890,
		MessageID:    42,
		MessageDate:  time.Now().Unix(),
		FileName:     "sample.mp4",
		FileCaption:  "caption",
		FileSize:     "1.00 MiB",
		DownloadDate: time.Now().Unix(),
	}
	if err := t.Execute(buf, sample); err != nil {
		return nil, fmt.Errorf("模板渲染失败：%v", err)
	}
	if strings.TrimSpace(buf.String()) == "" {
		return nil, fmt.Errorf("模板渲染结果为空")
	}
	return t, nil
}
