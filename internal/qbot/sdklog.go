// Package qbot 收拢 QQ 官方 SDK（botgo）的进程级公共设置。
package qbot

import (
	"fmt"
	"os"
	"sync"

	"github.com/tencent-connect/botgo/log"
)

var once sync.Once

// Quiet 关闭 botgo 自带控制台日志的 Info/Debug 输出。
// SDK 在每个 HTTP 调用后都会以 Info 级别打印完整请求体与响应体（含消息正文、openid），
// 网关只需要错误输出，避免刷屏与内容外泄。可在 main() 或包 init 里重复调用。
func Quiet() {
	once.Do(func() { log.DefaultLogger = sdkLogger{} })
}

type sdkLogger struct{}

func (sdkLogger) Debug(...interface{})          {}
func (sdkLogger) Info(...interface{})           {}
func (sdkLogger) Warn(...interface{})           {}
func (sdkLogger) Debugf(string, ...interface{}) {}
func (sdkLogger) Infof(string, ...interface{})  {}
func (sdkLogger) Warnf(string, ...interface{})  {}
func (sdkLogger) Sync() error                   { return nil }

func (sdkLogger) Error(v ...interface{}) {
	fmt.Fprintln(os.Stderr, append([]interface{}{"[qq-sdk] "}, v...)...)
}

func (sdkLogger) Errorf(format string, v ...interface{}) {
	fmt.Fprintf(os.Stderr, "[qq-sdk] "+format+"\n", v...)
}
