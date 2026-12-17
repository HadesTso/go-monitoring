# go-monitoring

**简体中文** | [English](README.en.md)

Go 1.21+ 的本机诊断包，只依赖标准库。导入包时没有监听或后台采样。显式调用 `Start` 才会在权限为 0700 的临时目录创建 Unix 套接字，用 `Close` 终止会话并清理。

## 安装

在调用方的 Go 模块中安装 v0.2.0。

```sh
go get github.com/HadesTso/go-monitoring@v0.2.0
```

## 本机实时看板

可直接运行发布版示例。

```sh
GOWORK=off go run github.com/HadesTso/go-monitoring/examples/web@v0.2.0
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
- `server.Close()` 关闭看板和 Unix 套接字。历史数据仅保存在当前进程内存里，进程退出即结束。短时定时命令需要在运行期间查看，跨次统计请在退出前另行保存任务摘要。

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
require github.com/HadesTso/go-monitoring v0.2.0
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
