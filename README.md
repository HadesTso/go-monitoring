# go-monitoring

**简体中文** | [English](README.en.md)

Go 1.21+ 的本机诊断包，只依赖标准库。导入包时没有监听或后台采样。显式调用 `Start` 才会在权限为 0700 的临时目录创建 Unix 套接字，用 `Close` 终止会话并清理。

## 安装

在调用方的 Go 模块中安装 v0.3.1。

```sh
go get github.com/HadesTso/go-monitoring@v0.3.1
```

## 任务结束后自动保存 HTML 报告

在仓库根目录运行[单次任务示例](examples/report/main.go)，进程退出后，双击终端打印的 HTML 文件即可离线查看。第二条命令模拟任务失败。

```sh
GOWORK=off go run ./examples/report -dir ./reports
GOWORK=off go run ./examples/report -dir ./reports -fail
```

已有服务只需在首次 `Begin` 前调用一次 `server.EnableReport("daily_report", "./reports")`。以下示例使用 `log` 和 `github.com/HadesTso/go-monitoring`，业务函数 `work` 在阶段结束时调用 `call.Step("fetch")` 和 `call.Step("save")`。监控启动或写入失败时仍返回原业务结果。

```go
func runJob(work func(*monitoring.Call) error) error {
    server, err := monitoring.Start(map[string][]string{
        "daily_report": {"fetch", "save"},
    })
    if err != nil {
        log.Print(err)
        return work(nil)
    }
    defer server.Close()
    if err := server.EnableReport("daily_report", "./reports"); err != nil {
        log.Print(err)
    }
    call := server.Begin("daily_report")
    jobErr := work(call)
    call.End(jobErr)
    if path, writeErr := call.Report(); writeErr != nil {
        log.Print(writeErr)
    } else if path != "" {
        log.Print(path)
    }
    return jobErr
}
```

- 每个 Server 可指定一个已注册的任务名。默认关闭。无需启动 Web 服务，也可和已有看板、Unix 观察会话共用。每次调用首次 `End` 时同步保存一份报告，同名并发调用各自使用随机文件名。新建目录权限为 `0700`，文件为 `0600`，请选择可信目录并自行管理历史文件。
- 可选的 `Report()` 只读取已保存的绝对路径或导出错误。未启用或尚未结束时返回空路径和 nil。同时未结束的调用超过 100 个时，新调用不再采样，`Report()` 返回错误。`End` 仍按原任务结果结束。在关闭服务和退出进程前，确保每条成功或失败路径都已执行完 `End`。进程被强制终止时无法保证生成报告。
- 报告显示任务名、起止时间、结果、总耗时和最多 16 个阶段的耗时及占比。总耗时计至 `End` 开始，错误仅记录失败状态。开始、有效阶段和结束时取样，运行期间每 500 毫秒采样一次。每次调用最多保留 301 个样本，长任务以降采样保留首尾。堆、协程、GC 和暂停时间反映整个进程，包含同期其他任务的活动。

## 本机实时看板

可直接运行发布版示例。

```sh
GOWORK=off go run github.com/HadesTso/go-monitoring/examples/web@v0.3.1
```

在仓库根目录启动[持续运行示例](examples/web/main.go)，打开终端打印的 `http://127.0.0.1:端口/`。示例循环执行模拟任务，展示实际测得的运行时数据、阶段耗时和模拟失败。按 Ctrl+C 退出。

```sh
GOWORK=off go run ./examples/web
```

默认随机分配本机端口。需要固定地址时可追加 `-port 8090`。HTML、样式和脚本内嵌在 Go 程序中，运行时可离线使用。看板仅绑定 IPv4 回环地址，同机用户可通过该地址访问。Unix 套接字仍可独立使用。

在长期运行的进程启动时注册观察点，再显式调用 `StartWeb`。以下片段假设外层函数返回 `error`。

```go
server, err := monitoring.Start(map[string][]string{
    "daily_report": {"fetch", "save"},
})
if err != nil {
    return err
}
defer server.Close()
url, err := server.StartWeb(0)
if err != nil {
    return err
}
fmt.Println(url)
```

每次任务开始时调用 `Begin`，每条退出路径都需要调用一次 `End`。以下示例中的 `fetch` 和 `save` 由业务方实现。

```go
call := server.Begin("daily_report")
rows, err := fetch()
call.Step("fetch")
if err == nil {
    err = save(rows)
    call.Step("save")
}
call.End(err)
```

- 每秒采集当前进程的堆内存、协程和累计 GC 次数，可切换最近 1 或 5 分钟。暂停按钮冻结页面刷新，后台继续采样。连接中断时页面自动重试。
- 看板启用后累计统计所有已注册观察点的调用。列表按开始时间展示最近 100 次，支持按名称、状态和最短耗时筛选。点击一行查看最多 16 个阶段的耗时。错误仅记录失败状态。
- `server.Close()` 关闭看板和 Unix 套接字。实时看板历史保存在进程内存中。短时定时命令可按上文开启离线报告。

## 任务生命周期（Task Lifecycle）

任务开始、结束、耗时和状态可通过公开的查询 API 读取，无需解析看板 JSON 或 Unix 套接字输出。启用 `StartWeb` 后，看板记录的最近 100 次调用可用 `Server.Calls()` 获得，运行中的任务同样可见，其 `Duration` 是查询时刻的实时耗时。

```go
server, err := monitoring.Start(map[string][]string{"job": {"fetch", "save"}})
if err != nil {
    return err
}
defer server.Close()
if _, err := server.StartWeb(0); err != nil {
    return err
}

call := server.Begin("job")
call.Step("fetch")
// 任务尚未结束即可查询到 StatusRunning 和实时耗时。
for _, record := range server.Calls() {
    fmt.Printf("#%d %s %s %s\n", record.ID, record.Point, record.Status, record.Duration)
}
call.Step("save")
call.End(nil)
fmt.Println("状态：", call.Status()) // success
```

- `TaskStatus` 显式表达四种状态：`StatusUnknown`（未观察/未开始）、`StatusRunning`（已 `Begin` 未 `End`）、`StatusSuccess`（`End(nil)`）、`StatusFailed`（`End(err)`）。`String()` 返回 `unknown`/`running`/`success`/`failed`；`(*Call).Status()` 查询单个调用，多协程安全。
- `Server.Calls()` 返回 `[]CallRecord`：调用序号、观察点、状态、开始时间、耗时、按 `Step` 顺序的阶段耗时和截断标记。结果是副本，可长期持有并并发读取，按开始时间从新到旧，最多 100 条。未启用看板、看板已关闭或 `Server` 为 nil 时返回 `nil`。
- `End(err)` 只记录首次结束的状态与总耗时（计至 `End` 入口），重复 `End` 不改变结果；错误内容不进入任何诊断输出。阶段耗时自上个有效 `Step` 或 `Begin` 起算，最多 16 个。
- 兼容说明：内部及 Unix/Web 输出仍使用 v0.3.0 的 `ok`/`error`/`running` 字符串，`TaskStatus` 只是新增的只读视图，不改变既有行为；空闲 `Server` 的 `Begin` 仍返回 nil。
- 可运行示例：`GOWORK=off go run ./examples/lifecycle`。

## 运行时指标（Runtime Metrics）

进程级的 CPU、堆内存、GC 和 Goroutine 采样，与具体任务观察点无关。在 `Start` 之后调用一次 `EnableRuntimeMetrics`，采样器就在独立协程按指定间隔运行，`Close` 时干净停止。默认间隔 1 秒（小于 10 毫秒按 10 毫秒处理），滚动窗口保留最近 5 分钟、最多 600 个样本。实现只依赖标准库：`runtime/metrics` 的 `/cpu/classes/total`、`/cpu/classes/idle` 等累计计数器相邻读数的差值换算为利用率，内存、GC 和协程数取自 `runtime.ReadMemStats`。CPU 类计数器只在 GC 的 STW 快照中刷新，采样间隔内没有 GC 时回退到标准库 `syscall.Getrusage` 的进程 CPU 时间（同样按 `GOMAXPROCS` 归一化）；非 Unix 平台仍只使用 runtime/metrics 计数器。

```go
server, err := monitoring.Start(map[string][]string{"job": {"fetch", "save"}})
if err != nil {
    return err
}
defer server.Close()
if err := server.EnableRuntimeMetrics(500 * time.Millisecond); err != nil {
    return err
}
// 任意协程可并发读取，互不影响。
latest := server.RuntimeMetrics()
history := server.RuntimeMetricsHistory() // 返回副本
fmt.Printf("CPU %.1f%% · 堆 %.2f MiB · Goroutine %d · GC %d\n",
    latest.CPUPercent, float64(latest.HeapAlloc)/(1<<20), latest.Goroutines, latest.GCCount)
fmt.Println("窗口样本数", len(history))
```

- `EnableRuntimeMetrics(interval time.Duration) error`：`interval <= 0` 使用默认 1 秒。每个 `Server` 只能启用一次；可在 `StartWeb`、`EnableReport` 之前或之后调用。未启用时 `RuntimeMetrics()` 返回零值，`RuntimeMetricsHistory()` 返回 `nil`，不会启动后台协程。
- `RuntimeMetrics()` 返回最近一次采样；`RuntimeMetricsHistory()` 返回滚动窗口内样本的副本。两者可被多个协程并发调用，返回值不与采样器共享内部状态。
- `CPUPercent` 取值 0–100，表示进程占用全部可用核心的比例（不按核心数平均）。首次采样没有基准读数，返回 0。指标覆盖**整个 Go 进程**，包含其他并发任务以及运行时自身的 GC、scavenge 活动，不是单个任务的统计。
- 启用后看板新增 CPU 利用率曲线，`/api/snapshot` 每个样本带 `cpu` 字段并提供最新读数的 `runtime` 对象；离线报告的「运行时指标」区块增加 CPU 趋势；Unix 套接字的 `dashboard` 命令增加 `cpu_percent`。即使未调用 `EnableRuntimeMetrics`，看板和报告在自身采样时也会带上 CPU 读数。
- 可运行示例：`GOWORK=off go run ./examples/runtime -interval 200ms`，同时打印公开 API 的读数并生成离线报告。

## Unix 套接字示例

在完整源码的根目录运行 `GOWORK=off go run ./examples/basic`。示例每 250 毫秒模拟一次任务，每第三次延迟约 35 毫秒后返回错误。在同一台机器上以相同用户打开另一个终端，将示例输出的套接字路径填入 `sock`，用支持 Unix 套接字的 `nc` 逐条查询。用 Ctrl+C 停止示例。

```sh
sock='替换为示例输出的套接字路径'
printf 'dashboard\n' | nc -U "$sock"
printf 'stack\n' | nc -U "$sock"
printf 'watch job 10s 3 errors\n' | nc -U "$sock"
printf 'trace job 10s 3 20ms\n' | nc -U "$sock"
```

- `dashboard` 输出协程数、Go 堆字节数、GC 次数和累计暂停纳秒数，以及可用的 Go 版本、模块版本和源码修订号。
- `stack` 按栈顶 5 层函数名聚合，最多展示 12 组。采集容量最多 4096 个协程，容量不足时仅返回数量和截断标记。
- `watch` 输出会话内序号、观察点、结果和总耗时。公用参数依次为观察点、时长、条数、筛选条件。条件支持 `all`、`errors` 或最小耗时（如 `20ms`）。
- `trace` 还会给出每个有效阶段距上个标记的耗时，单位微秒。按标记顺序计时，跨协程时把同一个 `*monitoring.Call` 随任务传递。每次调用最多记录 16 个阶段。

一次连接发送一行，响应为逐行 JSON。每个 `Server` 同时允许一个观察会话，最长 60 秒，采样前 1000 个候选调用，最多输出 50 条。仅观察会话期间开始并完成的调用。客户端提前断开时，会话可能保留到下一次输出或超时。

## 从另一个模块接入

本地联调时，假设调用方模块与 `go-monitoring` 源码目录同级，在调用方的 `go.mod` 中添加以下内容。

```go
require github.com/HadesTso/go-monitoring v0.3.1
replace github.com/HadesTso/go-monitoring => ../go-monitoring
```

```go
package main

import (
    "fmt"
    "github.com/HadesTso/go-monitoring"
)

func main() {
    server, err := monitoring.Start(map[string][]string{"job": {"decode", "work"}})
    if err != nil {
        fmt.Println(err)
        return
    }
    defer server.Close()
    fmt.Println(server.Socket())
    call := server.Begin("job")
    call.Step("decode")
    call.Step("work")
    call.End(nil)
}
```

上例演示一次调用的生命周期，调用结束后程序立即退出。要在运行中查询，请使用前面的持续运行示例。

仅预注册的固定观察点和阶段名参与输出，使用 1 至 48 个 ASCII 字母、数字、点、短横线或下划线。传入 `End(err)` 的错误仅用于判断成功与失败。未启用时可保留空的 `*monitoring.Server`，调用 `Begin`、`Step` 和 `End` 均安全。

## 验证

```sh
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
```

## 变更记录

- 2026-12-17：发布 v0.3.1，新增任务生命周期公开查询 API（`TaskStatus`、`CallRecord`、`Server.Calls()`、`(*Call).Status()`），运行中调用可见且带实时耗时；新增 `examples/lifecycle` 示例。不改变 v0.3.0 的行为与输出格式。
- 2026-12-17：发布 v0.3.0，新增进程级运行时指标采样与公开读取 API（`EnableRuntimeMetrics`、`RuntimeMetrics`、`RuntimeMetricsHistory`），看板、离线报告和 `dashboard` 命令加入 CPU 趋势。
- 2026-12-17：发布 v0.2.1，新增按任务显式启用的离线 HTML 报告，保留 v0.2.0 的 `Start`、`StartWeb`、`Begin`、`Step`、`End` 和 `Close` 调用方式。
