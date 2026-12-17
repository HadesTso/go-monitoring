// Package main 用本地模拟任务展示实时看板，不连接外部业务服务。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"time"

	"github.com/HadesTso/go-monitoring"
)

func main() {
	port := flag.Int("port", 0, "本机看板端口，默认随机")
	flag.Parse()
	tasks := []string{"account_sync", "daily_report", "material_import", "budget_check", "data_cleanup"}
	points := make(map[string][]string)
	for _, name := range tasks {
		points[name] = []string{"prepare", "fetch", "process", "save"}
	}
	server, err := monitoring.Start(points)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer server.Close()
	url, err := server.StartWeb(*port)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println("实时看板", url)
	fmt.Println("Unix 套接字", server.Socket())
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	ticker := time.NewTicker(650 * time.Millisecond)
	defer ticker.Stop()
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			go simulate(server.Begin(tasks[i%len(tasks)]), i)
		}
	}
}

// 用有界的临时缓冲区和不同阶段的延迟产生真实的堆、GC 和跨协程计时。
func simulate(call *monitoring.Call, n int) {
	buf := make([]byte, (1+n%6)*128*1024)
	time.Sleep(time.Duration(30+n%5*40) * time.Millisecond)
	call.Step("prepare")
	time.Sleep(time.Duration(150+n%7*115) * time.Millisecond)
	call.Step("fetch")
	if n%7 == 0 {
		call.End(errors.New("simulated failure"))
		return
	}
	time.Sleep(time.Duration(60+n%9*95) * time.Millisecond)
	call.Step("process")
	time.Sleep(time.Duration(50+n%4*75) * time.Millisecond)
	runtime.KeepAlive(buf)
	call.Step("save")
	call.End(nil)
}
