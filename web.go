package monitoring

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed web/index.html web/dashboard.css web/dashboard.js
var webFiles embed.FS

const (
	sampleLimit = 301 // 包括五分钟前的起始点
	callLimit   = 100
)

type webSample struct {
	At         int64   `json:"at"`  // Unix 毫秒
	CPU        float64 `json:"cpu"` // 采样间隔内的进程 CPU 利用率（0-100）
	Heap       uint64  `json:"heap"`
	Goroutines int     `json:"goroutines"`
	GC         uint32  `json:"gc"`
	Pause      uint64  `json:"pause"` // 累计 GC 暂停纳秒数
}

type webCall struct {
	ID        uint64    `json:"id"`
	Point     string    `json:"point"`
	Start     int64     `json:"start"`
	Result    string    `json:"result"`
	Total     int64     `json:"total_us"`
	Stages    []stage   `json:"stages,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	began     time.Time // 运行中的耗时使用单调时钟
}

type webSnapshot struct {
	PID      int            `json:"pid"`
	Go       string         `json:"go"`
	Platform string         `json:"platform"`
	Uptime   int64          `json:"uptime_ms"` // 从看板启动开始计时
	Samples  []webSample    `json:"samples"`
	Runtime  *RuntimeSample `json:"runtime,omitempty"` // 运行时指标启用时为最近一次采样
	Calls    []webCall      `json:"calls"`
	Running  uint64         `json:"running"`
	Success  uint64         `json:"success"`
	Failed   uint64         `json:"failed"`
}

type webDashboard struct {
	http                   *http.Server
	started                time.Time
	mu                     sync.Mutex
	samples                []webSample
	calls                  [callLimit]webCall
	total, success, failed uint64
	runtime                atomic.Pointer[runtimeSampler]
}

// StartWeb 在 IPv4 回环地址上启动中文看板并返回访问地址，端口 0 由系统分配。
// 看板启用后按秒采样，并记录所有已注册观察点。Server.Close 同时关闭两种入口。
func (s *Server) StartWeb(port int) (string, error) {
	if s == nil || s.ctx == nil {
		return "", errors.New("monitoring: server not started")
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.ctx.Err() != nil {
		return "", errors.New("monitoring: server closed")
	}
	if s.web.Load() != nil {
		return "", errors.New("monitoring: web dashboard already running")
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	web := &webDashboard{started: time.Now(), samples: make([]webSample, 0, sampleLimit)}
	web.runtime.Store(s.runtime.Load())
	web.http = &http.Server{Addr: addr, Handler: web, ReadTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	web.sample()
	s.web.Store(web)
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		_ = web.http.Serve(ln)
	}()
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				web.sample()
			}
		}
	}()
	return "http://" + addr + "/", nil
}

func processSample() webSample {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return webSample{At: time.Now().UnixMilli(), CPU: processCPU.utilization(), Heap: m.HeapAlloc, Goroutines: runtime.NumGoroutine(), GC: m.NumGC, Pause: m.PauseTotalNs}
}

func (w *webDashboard) sample() {
	sample := processSample()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.samples) == sampleLimit {
		copy(w.samples, w.samples[1:])
		w.samples = w.samples[:sampleLimit-1]
	}
	w.samples = append(w.samples, sample)
}

func (w *webDashboard) begin(point string, now time.Time) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total++
	w.calls[w.total%callLimit] = webCall{ID: w.total, Point: point, Start: now.UnixMilli(), Result: "running", began: now}
	return w.total
}

func (w *webDashboard) update(id uint64, result callResult) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// 迟到的结束事件仍计入累计值，禁止覆盖已复用的槽位。
	if result.Result == "error" {
		w.failed++
	} else if result.Result == "ok" {
		w.success++
	}
	call := &w.calls[id%callLimit]
	if call.ID != id {
		return
	}
	// Step 只追加，快照只读取已发布的不可变前缀。
	call.Stages = result.Stages
	call.Truncated = result.Truncated
	if result.Result != "" {
		call.Result = result.Result
		call.Total = result.Total
	}
}

func (w *webDashboard) snapshot() webSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	calls := make([]webCall, 0, callLimit)
	for id := w.total; id > 0 && len(calls) < callLimit; id-- {
		call := w.calls[id%callLimit]
		if call.Result == "running" {
			call.Total = now.Sub(call.began).Microseconds()
		}
		calls = append(calls, call)
	}
	var latest *RuntimeSample
	if sampler := w.runtime.Load(); sampler != nil {
		sample := sampler.Latest()
		latest = &sample
	}
	return webSnapshot{PID: os.Getpid(), Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH, Uptime: now.Sub(w.started).Milliseconds(),
		Samples: append([]webSample(nil), w.samples...), Runtime: latest, Calls: calls, Running: w.total - w.success - w.failed, Success: w.success, Failed: w.failed}
}

func (w *webDashboard) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	h := out.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	// 固定 Host 防止 DNS 重绑定。跨站表单、脚本和嵌入请求均不能读取快照。
	site, origin := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
	if r.Host != w.http.Addr || (origin != "" && origin != "http://"+w.http.Addr) || (site != "" && site != "none" && site != "same-origin") {
		http.Error(out, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/api/snapshot":
		if r.Header.Get("X-Monitoring") != "dashboard" {
			out.WriteHeader(http.StatusForbidden)
			return
		}
		h.Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(out).Encode(w.snapshot())
	case "/", "/dashboard.css", "/dashboard.js":
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		contentType := map[string]string{"/index.html": "text/html", "/dashboard.css": "text/css", "/dashboard.js": "text/javascript"}
		h.Set("Content-Type", contentType[path]+"; charset=utf-8")
		data, _ := webFiles.ReadFile("web" + path)
		_, _ = out.Write(data)
	default:
		http.NotFound(out, r)
	}
}
