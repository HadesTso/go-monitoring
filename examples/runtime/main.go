// Package main 演示进程级运行时指标：看板趋势、公开读取 API 与离线报告。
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
	interval := flag.Duration("interval", 200*time.Millisecond, "运行时指标采样间隔")
	dir := flag.String("dir", "./reports", "报告保存目录")
	flag.Parse()

	server, err := monitoring.Start(map[string][]string{"job": {"prepare", "work"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer server.Close()

	// 按间隔采样 CPU、堆内存、GC 和 Goroutine，保留最近五分钟的有界历史。
	// 指标覆盖整个 Go 进程，包含同一进程内的其他并发任务。
	if err := server.EnableRuntimeMetrics(*interval); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	if err := server.EnableReport("job", *dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	url, err := server.StartWeb(0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println("实时看板", url)

	call := server.Begin("job")
	failed := simulate(call)
	call.End(failed)

	if path, writeErr := call.Report(); writeErr != nil {
		fmt.Fprintln(os.Stderr, writeErr)
	} else {
		fmt.Println("离线报告", path)
	}

	latest := server.RuntimeMetrics()
	fmt.Printf("最近采样：CPU %.1f%% · 堆 %.2f MiB · Goroutine %d · GC %d\n",
		latest.CPUPercent, float64(latest.HeapAlloc)/(1<<20), latest.Goroutines, latest.GCCount)
	fmt.Printf("滚动窗口样本数：%d\n", len(server.RuntimeMetricsHistory()))
}

// 用临时缓冲区和不同阶段的延迟产生真实的堆、GC 与 CPU 变化，无需外部服务。
func simulate(call *monitoring.Call) error {
	buf := make([]byte, 4<<20)
	time.Sleep(300 * time.Millisecond)
	call.Step("prepare")
	for i := 0; i < 6; i++ {
		data := make([]byte, 3<<20)
		time.Sleep(180 * time.Millisecond)
		runtime.KeepAlive(data)
	}
	call.Step("work")
	time.Sleep(200 * time.Millisecond)
	runtime.KeepAlive(buf)
	return errors.New("示例失败：报告同样保留失败调用的指标")
}
