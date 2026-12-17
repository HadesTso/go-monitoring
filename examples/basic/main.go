// Package main 通过模拟解析和异步处理演示本机诊断。
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/HadesTso/go-monitoring"
)

func main() {
	server, err := monitoring.Start(map[string][]string{"job": {"decode", "work"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer server.Close()
	fmt.Println(server.Socket())
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			call := server.Begin("job")
			call.Step("decode")
			// 同一调用指针随任务交给工作协程，耗时包含调度等待。
			go func(n int, call *monitoring.Call) {
				var err error
				if n%3 == 0 {
					time.Sleep(35 * time.Millisecond)
					err = errors.New("simulated failure")
				}
				call.Step("work")
				call.End(err)
			}(i, call)
		}
	}
}
