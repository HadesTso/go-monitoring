// Package main 用一次模拟任务演示退出后可离线阅读的 HTML 报告。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/HadesTso/go-monitoring"
)

func main() {
	dir := flag.String("dir", "./reports", "报告保存目录")
	fail := flag.Bool("fail", false, "模拟写入失败")
	flag.Parse()
	server, err := monitoring.Start(map[string][]string{"daily_report": {"prepare", "fetch", "process", "save"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer server.Close()
	if err := server.EnableReport("daily_report", *dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	call := server.Begin("daily_report")
	err = simulate(call, *fail)
	call.End(err)
	if path, writeErr := call.Report(); writeErr != nil {
		fmt.Fprintln(os.Stderr, writeErr)
	} else {
		fmt.Println(path)
	}
}

// 通过临时缓冲区和并发等待产生真实变化，无需访问外部服务。
func simulate(call *monitoring.Call, fail bool) error {
	time.Sleep(350 * time.Millisecond)
	call.Step("prepare")
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func() {
			buf := make([]byte, 2<<20)
			time.Sleep(1400 * time.Millisecond)
			runtime.KeepAlive(buf)
			done <- struct{}{}
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	call.Step("fetch")
	for i := 0; i < 6; i++ {
		data := make([]byte, 3<<20)
		time.Sleep(180 * time.Millisecond)
		runtime.KeepAlive(data)
	}
	call.Step("process")
	time.Sleep(620 * time.Millisecond)
	call.Step("save")
	if fail {
		return errors.New("模拟写入失败")
	}
	return nil
}
