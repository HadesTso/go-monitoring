package monitoring

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func waitSamples(t *testing.T, rs *runtimeSampler, min int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for len(rs.History()) < min {
		if time.Now().After(deadline) {
			t.Fatalf("等待采样超时，现有 %d 个", len(rs.History()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 多个协程在采样器持续写入的同时读取最新样本与历史，供 -race 检测数据竞争。
func TestRuntimeSamplerConcurrentReaders(t *testing.T) {
	s := newRuntimeSampler(10 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	var sampler sync.WaitGroup
	sampler.Add(1)
	go func() {
		defer sampler.Done()
		s.run(ctx)
	}()
	s.sampleOnce()

	var readers sync.WaitGroup
	for i := 0; i < 8; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for j := 0; j < 200; j++ {
				_ = s.Latest()
				for _, sample := range s.History() {
					_ = sample.CPUPercent + float64(sample.Goroutines)
				}
			}
		}()
	}
	readers.Wait()
	cancel()
	sampler.Wait()
	if len(s.History()) == 0 {
		t.Fatal("并发读取期间没有产生样本")
	}
}

// 取消后采样协程必须退出，且不再产生新样本。
func TestRuntimeSamplerCleanShutdown(t *testing.T) {
	s := newRuntimeSampler(10 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.run(ctx)
	}()
	waitSamples(t, s, 2)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("采样协程未退出")
	}
	before := len(s.History())
	time.Sleep(60 * time.Millisecond)
	if after := len(s.History()); after != before {
		t.Fatalf("关闭后仍在采样：%d -> %d", before, after)
	}
}

// CPU 类计数器可能数个间隔都不刷新，此时 rusage 回退应给出非零利用率。
func TestCPUTrackerUtilizationUnderLoad(t *testing.T) {
	tracker := newCPUTracker()
	_ = tracker.utilization() // 建立基准
	stop := make(chan struct{})
	go func() {
		var x uint64
		for {
			select {
			case <-stop:
				return
			default:
				x = x*3 + 1
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	percent := tracker.utilization()
	if percent <= 0 || percent > 100 {
		t.Fatal("占用 CPU 后利用率异常", percent)
	}
}

func TestRuntimeSamplerBoundedWindow(t *testing.T) {
	s := newRuntimeSampler(time.Second)
	for i := 0; i < maxRuntimeSamples+50; i++ {
		s.sampleOnce()
	}
	if n := len(s.History()); n > maxRuntimeSamples {
		t.Fatalf("样本数超过上限：%d", n)
	}
}

func TestEnableRuntimeMetricsAPI(t *testing.T) {
	var nilServer *Server
	if sample := nilServer.RuntimeMetrics(); sample != (RuntimeSample{}) {
		t.Fatal("空服务的采样应为零值")
	}
	if nilServer.RuntimeMetricsHistory() != nil || nilServer.EnableRuntimeMetrics(0) == nil {
		t.Fatal("空服务仍启用了采样")
	}

	s := local(t)
	if s.RuntimeMetricsHistory() != nil || s.RuntimeMetrics() != (RuntimeSample{}) {
		t.Fatal("默认启动了采样")
	}
	if err := s.EnableRuntimeMetrics(0); err != nil { // 非正间隔使用默认值
		t.Fatal(err)
	}
	first := s.RuntimeMetrics()
	if first.At.IsZero() || first.Goroutines <= 0 {
		t.Fatal("启用后没有立即采样", first)
	}
	if err := s.EnableRuntimeMetrics(time.Second); err == nil {
		t.Fatal("重复启用应失败")
	}
	if n := len(s.RuntimeMetricsHistory()); n == 0 {
		t.Fatal("历史为空")
	}
	// 返回值是副本，修改后不影响采样器内部状态。
	history := s.RuntimeMetricsHistory()
	history[0].CPUPercent = -1
	if s.RuntimeMetricsHistory()[0].CPUPercent == -1 {
		t.Fatal("历史副本与内部状态共享")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableRuntimeMetrics(time.Second); err == nil {
		t.Fatal("关闭后仍可启用")
	}
}

func TestWebSnapshotIncludesRuntimeMetrics(t *testing.T) {
	s := local(t)
	addr := startDashboard(t, s)
	if err := s.EnableRuntimeMetrics(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	waitSamples(t, s.runtime.Load(), 2)

	req, err := http.NewRequest(http.MethodGet, addr+"api/snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Monitoring", "dashboard")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatal("快照状态码", res.StatusCode)
	}
	var snap struct {
		Samples []webSample    `json:"samples"`
		Runtime *RuntimeSample `json:"runtime"`
	}
	if err := json.NewDecoder(res.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if snap.Runtime == nil || snap.Runtime.CPUPercent < 0 || len(snap.Samples) == 0 {
		t.Fatal("快照缺少运行时指标", snap)
	}
	raw, _ := json.Marshal(snap)
	for _, key := range []string{`"cpu"`, `"heap"`, `"goroutines"`, `"gc"`, `"cpu_percent"`, `"gc_count"`} {
		if !json.Valid(raw) || !strings.Contains(string(raw), key) {
			t.Fatal("快照缺少字段", key)
		}
	}
}
