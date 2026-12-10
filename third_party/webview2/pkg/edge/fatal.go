//go:build windows
// +build windows

package edge

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/jchv/go-webview2/internal/w32"
)

// 上游在环境/控制器创建失败时直接 log.Fatal：windowsgui 构建没有控制台，
// 结果就是进程静默消失。这里改成记录错误 + 结束消息循环，交给上层退回浏览器。

var (
	fatalMu  sync.Mutex
	fatalErr error
	readyFlg atomic.Bool
)

// NoteFatal 记录致命错误并请求消息循环退出。
// 只能在窗口所属线程调用（PostQuitMessage 作用于当前线程）。
func NoteFatal(err error) {
	if err == nil {
		return
	}
	fatalMu.Lock()
	if fatalErr == nil {
		fatalErr = err
	}
	fatalMu.Unlock()
	_, _, _ = w32.User32PostQuitMessage.Call(0)
}

// SetFatal 只记录错误，不碰消息循环：给非 UI 线程（初始化看门狗）用，
// 由调用方自己把 WM_QUIT 投递到窗口所属线程。
func SetFatal(err error) {
	if err == nil {
		return
	}
	fatalMu.Lock()
	if fatalErr == nil {
		fatalErr = err
	}
	fatalMu.Unlock()
}

// Fatal 返回记录到的致命错误（没有则为 nil）。
func Fatal() error {
	fatalMu.Lock()
	defer fatalMu.Unlock()
	return fatalErr
}

// ResetFatal 清空记录，供同一进程内重试。
func ResetFatal() {
	fatalMu.Lock()
	fatalErr = nil
	fatalMu.Unlock()
}

// MarkReady 标记 WebView2 控制器已创建、页面可以加载。
func MarkReady() { readyFlg.Store(true) }

// IsReady 报告控制器是否已就绪。
func IsReady() bool { return readyFlg.Load() }

func fatalf(format string, a ...interface{}) {
	NoteFatal(fmt.Errorf(format, a...))
}
