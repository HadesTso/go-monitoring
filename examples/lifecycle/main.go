// Package main 演示任务生命周期的公开查询 API：运行中可见的调用与实时耗时、
// 结束后的状态与总耗时，以及各阶段耗时。
package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/HadesTso/go-monitoring"
)

func main() {
	server, err := monitoring.Start(map[string][]string{"job": {"fetch", "save"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer server.Close()
	if _, err := server.StartWeb(0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}

	// 任务运行中即可通过公开 API 查询到状态与截至当前的耗时。
	running := server.Begin("job")
	running.Step("fetch")
	time.Sleep(120 * time.Millisecond)
	printRecords("运行中", server.Calls())

	running.Step("save")
	running.End(nil)

	// 失败任务只保留失败状态，错误信息不进入诊断输出。
	failed := server.Begin("job")
	failed.End(errors.New("private-detail"))
	printRecords("结束后", server.Calls())
}

func printRecords(label string, records []monitoring.CallRecord) {
	fmt.Printf("%s：%d 条记录\n", label, len(records))
	for _, record := range records {
		fmt.Printf("  #%d %s status=%s start=%s duration=%s stages=%d\n",
			record.ID, record.Point, record.Status, record.Start.Format(time.RFC3339Nano), record.Duration, len(record.Stages))
		for _, stage := range record.Stages {
			fmt.Printf("    - %s %s\n", stage.Name, stage.Duration)
		}
	}
}
