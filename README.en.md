# go-monitoring

[简体中文](README.md) | **English**

Inspect a running Go process, watch calls for errors, and trace where time goes across goroutines. go-monitoring requires Go 1.21 or later and uses only the standard library.

Diagnostics are off by default. Call `Start` to open a Unix domain socket in a private temporary directory (mode `0700`). Call `Close` to end the session and remove the socket and directory.

## Run the example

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
require github.com/HadesTso/go-monitoring v0.0.0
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
