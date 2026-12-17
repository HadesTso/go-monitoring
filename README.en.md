# go-monitoring

[简体中文](README.md) | **English**

Inspect a running Go process, watch calls for errors, and trace where time goes across goroutines. go-monitoring requires Go 1.21 or later and uses only the standard library.

Diagnostics are off by default. Call `Start` to open a Unix domain socket in a private temporary directory (mode `0700`). Call `Close` to end the session and remove the socket and directory.

## Install

Run this command in your application's Go module to install v0.3.1.

```sh
go get github.com/HadesTso/go-monitoring@v0.3.1
```

## Save an offline HTML report when a job ends

From the repository root, run the [single-job example](examples/report/main.go) and open the printed HTML file after the process exits. The second command simulates a job failure.

```sh
GOWORK=off go run ./examples/report -dir ./reports
GOWORK=off go run ./examples/report -dir ./reports -fail
```

For an existing server, call `server.EnableReport("daily_report", "./reports")` once before the first `Begin`. This example imports `log` and `github.com/HadesTso/go-monitoring`. Inside `work`, call `call.Step("fetch")` and `call.Step("save")` as each stage ends. The wrapper returns the job's own result even if diagnostics or file creation fail.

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

- Reports are opt-in for one registered point per server. They work independently of the web dashboard and alongside Unix observations. The first `End` per call writes a self-contained Chinese HTML file synchronously. Concurrent runs get unique filenames. Choose a trusted directory and manage file retention there. New directories use mode `0700` and files use `0600`.
- The optional `Report()` accessor returns the absolute path or export error. It returns an empty path and nil when disabled or before completion. When more than 100 calls are unfinished, new calls are not sampled and `Report()` returns an error. `End` still finishes with the job's own result. Wait for all calls to finish `End` on both success and failure before closing the server and exiting. Forced termination can interrupt export.
- Each file shows the point name, start and end times, status, total duration up to the start of `End`, and the duration and percentage of up to 16 stages. Errors appear only as failure status. The sampler reads the runtime at the start, each recorded stage, the end, and every 500 ms during the call. Long runs keep up to 301 samples by downsampling while retaining both endpoints. Heap usage, goroutines, GC cycles and pause time cover the entire process, including concurrent work.

## Local web dashboard

Run the published demo directly with Go.

```sh
GOWORK=off go run github.com/HadesTso/go-monitoring/examples/web@v0.3.1
```

Run the [continuous demo](examples/web/main.go) from the repository root and open the printed `http://127.0.0.1:port/` URL. The Chinese dashboard shows live Go runtime samples and measured stage times for simulated jobs, including failures. Press Ctrl+C to stop.

```sh
GOWORK=off go run ./examples/web
```

The demo picks a free port by default. Append `-port 8090` to use a fixed port. The binary embeds all HTML, CSS, and JavaScript for offline use. The listener binds to IPv4 loopback only. Other users on the same machine can access the URL. The Unix socket remains available independently.

Register your points once when the process starts, then opt into the dashboard with `StartWeb`. This snippet assumes an enclosing function that returns an error.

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

Call `Begin` for each job and `End` once on every exit path. Substitute your application’s own `fetch` and `save` functions.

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

- The server samples heap usage, goroutine count, and cumulative GC cycles every second. View the last minute or five minutes. Pausing the page keeps the sampler running. The page retries automatically after a disconnect.
- Counters cover registered calls since the dashboard started. Search the 100 most recently started calls by name, status, and minimum duration. Select a row to inspect up to 16 stages. Errors appear only as failure status.
- `server.Close()` closes both listeners. Live dashboard history lives in process memory. For short-lived jobs, enable offline reports as described above.

## Task lifecycle

Task start, end, duration and status are available through a public query API — no need to parse the dashboard JSON or Unix socket output. Once `StartWeb` is enabled, the 100 most recent calls tracked by the dashboard are available via `Server.Calls()`, including in-flight calls whose `Duration` is the elapsed time at query time.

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
// The running call is already visible with a live duration.
for _, record := range server.Calls() {
    fmt.Printf("#%d %s %s %s\n", record.ID, record.Point, record.Status, record.Duration)
}
call.Step("save")
call.End(nil)
fmt.Println("status:", call.Status()) // success
```

- `TaskStatus` makes the four states explicit: `StatusUnknown` (not observed / not started), `StatusRunning` (`Begin` without `End`), `StatusSuccess` (`End(nil)`) and `StatusFailed` (`End(err)`). `String()` returns `unknown`/`running`/`success`/`failed`; `(*Call).Status()` queries a single call and is safe across goroutines.
- `Server.Calls()` returns `[]CallRecord`: call ID, point, status, start time, duration, stage durations in `Step` order and the truncation flag. The result is a copy that callers may retain and read concurrently. Records are newest first, capped at 100. It returns `nil` when the dashboard was never enabled, has been closed, or the `Server` is nil.
- `End(err)` records only the first completion status and total duration (measured up to entry into `End`); repeated `End` calls change nothing, and error text never enters diagnostic output. Stage durations run from `Begin` or the previous registered `Step`, up to 16 stages.
- Compatibility: internals and Unix/web output keep the v0.3.0 `ok`/`error`/`running` strings. `TaskStatus` is an added read-only view that changes neither behavior nor output. `Begin` on an idle `Server` still returns nil.
- Runnable example: `GOWORK=off go run ./examples/lifecycle`.

## Runtime metrics

Process-wide sampling of CPU, heap memory, GC and goroutine count, independent of any task observation point. Call `EnableRuntimeMetrics` once after `Start`; a dedicated goroutine samples at the chosen interval and `Close` stops it cleanly. The default interval is one second (values below 10 ms are clamped to 10 ms), and a bounded rolling window keeps the last five minutes, capped at 600 samples. The implementation uses only the standard library: CPU utilization comes from deltas of the cumulative `runtime/metrics` `/cpu/classes/total` and `/cpu/classes/idle` counters, while memory, GC and goroutines come from `runtime.ReadMemStats`. The CPU-class counters only refresh at GC stop-the-world snapshots; when no GC occurs during a sampling interval, the sampler falls back to process CPU time from the standard library's `syscall.Getrusage` (normalized by `GOMAXPROCS` as well). Non-Unix platforms keep using only the runtime/metrics counters.

```go
server, err := monitoring.Start(map[string][]string{"job": {"fetch", "save"}})
if err != nil {
    return err
}
defer server.Close()
if err := server.EnableRuntimeMetrics(500 * time.Millisecond); err != nil {
    return err
}
// Any goroutine may read concurrently; the two calls do not share state.
latest := server.RuntimeMetrics()
history := server.RuntimeMetricsHistory() // a copy
fmt.Printf("CPU %.1f%% · heap %.2f MiB · goroutines %d · GC %d\n",
    latest.CPUPercent, float64(latest.HeapAlloc)/(1<<20), latest.Goroutines, latest.GCCount)
fmt.Println("window size", len(history))
```

- `EnableRuntimeMetrics(interval time.Duration) error`: `interval <= 0` selects the one-second default. It can be called only once per `Server`, before or after `StartWeb` / `EnableReport`. When disabled, `RuntimeMetrics()` returns a zero value, `RuntimeMetricsHistory()` returns `nil`, and no background goroutine is started.
- `RuntimeMetrics()` returns the latest sample; `RuntimeMetricsHistory()` returns a copy of the rolling window. Both are safe for concurrent readers and never expose internal state.
- `CPUPercent` is in the range 0–100 and expresses the share of all available cores used by the process (not divided by core count). The first sample has no baseline and returns 0. Metrics cover the **entire Go process**, including other concurrent tasks and the runtime's own GC and scavenging activity; they are not per-call figures.
- Once enabled, the dashboard adds a CPU utilization chart, `/api/snapshot` carries a `cpu` field on every sample plus a latest `runtime` object, the offline report's runtime-metrics section adds a CPU trend, and the Unix `dashboard` command adds `cpu_percent`. Dashboard and report sampling also include CPU even without calling `EnableRuntimeMetrics`.
- Runnable example: `GOWORK=off go run ./examples/runtime -interval 200ms`, which prints the public API readings and generates an offline report.

## Unix socket example

From the repository root, run the [example](examples/basic/main.go) with the following command.

```sh
GOWORK=off go run ./examples/basic
```

The example prints the socket path and runs a simulated job every 250 ms. Every third job waits about 35 ms and returns an error.

Open a second terminal on the same machine using the same account. Set `sock` to the printed path and run the commands below one at a time. You need a version of `nc` that supports Unix domain sockets (`-U`). Press Ctrl+C in the first terminal to stop the example.

```sh
sock='paste the socket path here'
printf 'dashboard\n' | nc -U "$sock"
printf 'stack\n' | nc -U "$sock"
printf 'watch job 10s 3 errors\n' | nc -U "$sock"
printf 'trace job 10s 3 20ms\n' | nc -U "$sock"
```

Each connection accepts one command and returns one JSON value per line.

| Command | Output |
| --- | --- |
| `dashboard` | Goroutine count, heap usage in bytes, garbage collection count, cumulative GC pause time in nanoseconds, Go version, and module version and source revision when available. |
| `stack` | The 12 largest groups of goroutines, grouped by the top five function names on each stack. The snapshot holds up to 4,096 goroutines. If it overflows, the response contains only the goroutine count and `truncated: true`. |
| `watch` | A session-local call ID, the registered observation point, the result (`ok` or `error`), and total elapsed time in microseconds. |
| `trace` | All `watch` fields plus up to 16 stage durations in microseconds. Each duration starts at `Begin` or the previous registered `Step`. |

For both `watch` and `trace`, pass the observation point, session duration, result limit, and filter in that order. Use `all` for every result, `errors` for failed calls, or a minimum total duration such as `20ms` for slow calls. In the example, both queries should pick up every third job.

Each `Server` allows one active observation session at a time. A session lasts up to 60 seconds, samples the first 1,000 calls at the selected point, and returns up to 50 matching results. Calls must start and finish during the session. If the client disconnects early, the session may remain active until the next write or timeout.

## Use the package from another module

For local development, place your module and the `go-monitoring` checkout in sibling directories. Add these lines to your module’s `go.mod` file.

```go
require github.com/HadesTso/go-monitoring v0.3.1
replace github.com/HadesTso/go-monitoring => ../go-monitoring
```

Register the `job` observation point and its two stages, `decode` and `work`, when you start the server.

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

This program exits after one call. Use the [long-running example](examples/basic/main.go) to try the commands while the process is running.

- Register fixed point and stage names of 1–48 ASCII characters. Use letters, digits, periods, hyphens, and underscores. Only registered names appear in the output.
- To trace work across goroutines, pass the same `*monitoring.Call` with the job. Stage times include time spent waiting between markers.
- `End(err)` checks only whether `err` is nil. Error messages stay out of the diagnostic output.
- When diagnostics are disabled, you can leave `*monitoring.Server` nil. Calling `Begin` on a nil server returns a nil call, and both `Step` and `End` are safe to call on it.

## Verify the package

Run these commands from the repository root.

```sh
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
```

## Change log

- 2026-12-17: Released v0.3.1 with a public task lifecycle query API (`TaskStatus`, `CallRecord`, `Server.Calls()`, `(*Call).Status()`) with visibility into running calls and live elapsed time, plus the `examples/lifecycle` demo. No change to v0.3.0 behavior or output formats.
- 2026-12-17: Released v0.3.0 with process-wide runtime metrics sampling and public readers (`EnableRuntimeMetrics`, `RuntimeMetrics`, `RuntimeMetricsHistory`), with CPU trends in the dashboard, offline report, and `dashboard` command.
- 2026-12-17: Released v0.2.1 with opt-in offline HTML reports, keeping the v0.2.0 `Start`, `StartWeb`, `Begin`, `Step`, `End`, and `Close` call patterns.
