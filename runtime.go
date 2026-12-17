package monitoring

import (
	"context"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultRuntimeInterval = time.Second           // EnableRuntimeMetrics 未指定间隔时的默认值
	minRuntimeInterval     = 10 * time.Millisecond // 防止过短间隔造成忙等
	runtimeWindow          = 5 * time.Minute       // 滚动窗口保留最近五分钟
	maxRuntimeSamples      = 600                   // 与间隔无关的硬上限，约束极小间隔下的内存占用
)

// RuntimeSample 是一次进程级运行时采样。所有指标覆盖整个 Go 进程，包含同一进程内的
// 其他并发任务；CPUPercent 为采样间隔内进程占用的 CPU 比例（0-100，按全部可用核心计）。
type RuntimeSample struct {
	At           time.Time `json:"at"`
	CPUPercent   float64   `json:"cpu_percent"`
	HeapAlloc    uint64    `json:"heap_alloc_bytes"`
	Goroutines   int       `json:"goroutines"`
	GCCount      uint32    `json:"gc_count"`
	GCPauseTotal uint64    `json:"gc_pause_total_ns"` // 累计 GC 暂停纳秒数
}

// CPU 类计数器为累计浮点值，/cpu/classes/total 表示进程可用的总 CPU 时间
// （按 GOMAXPROCS 缩放），total 减 idle 即进程实际占用时间，涵盖 user、system
// 及 GC/scavenge 各类。/cpu/classes/system 在不同 Go 版本中的 Kind 不稳定，
// 利用率计算不需要它，因此不读取。
var cpuMetricNames = []string{
	"/cpu/classes/total:cpu-seconds",
	"/cpu/classes/idle:cpu-seconds",
}

// cpuTracker 将相邻两次读数的 CPU 计数器差值换算为利用率。互斥锁保证看板、报告与
// 采样器的并发调用串行计算，前一次读数只被消费一次。
type cpuTracker struct {
	mu                  sync.Mutex
	samples             []metrics.Sample
	prevTotal, prevIdle float64 // runtime/metrics CPU 类计数器的上次读数
	prevProcCPU         float64 // rusage 进程 CPU 时间的上次读数
	prevAt              time.Time
}

func newCPUTracker() *cpuTracker {
	t := &cpuTracker{samples: make([]metrics.Sample, len(cpuMetricNames))}
	for i, name := range cpuMetricNames {
		t.samples[i].Name = name
	}
	return t
}

// utilization 返回自上次调用以来进程占用全部可用 CPU 的百分比（0-100）。
// 首次调用没有基准读数，返回 0。
//
// 首选 runtime/metrics 的 CPU 类计数器差值：busy = total - idle，包含 user、
// system 及 GC/scavenge 各类。这些计数器只在 GC 的 STW 快照中刷新，若采样间隔内
// 没有发生 GC，则改用标准库 rusage 的进程 CPU 时间（同样按 GOMAXPROCS 归一化），
// 避免无 GC 时利用率恒为 0。
func (t *cpuTracker) utilization() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	metrics.Read(t.samples)
	total := t.samples[0].Value.Float64()
	idle := t.samples[1].Value.Float64()
	now := time.Now()
	procCPU, rusageOK := processCPUTime()
	percent := 0.0
	if !t.prevAt.IsZero() && now.After(t.prevAt) {
		elapsed := now.Sub(t.prevAt).Seconds()
		if total > t.prevTotal {
			busy := (total - t.prevTotal) - (idle - t.prevIdle)
			if busy < 0 {
				busy = 0
			}
			percent = 100 * busy / (total - t.prevTotal)
		} else if rusageOK && elapsed > 0 && procCPU > t.prevProcCPU {
			cores := float64(max(runtime.GOMAXPROCS(0), 1))
			percent = 100 * (procCPU - t.prevProcCPU) / (elapsed * cores)
			if percent > 100 {
				percent = 100
			}
		}
	}
	t.prevTotal, t.prevIdle = total, idle
	if rusageOK {
		t.prevProcCPU = procCPU
	}
	t.prevAt = now
	return percent
}

// processCPU 是看板、报告和采样器共用的 CPU 读数来源，确保各视图口径一致。
var processCPU = newCPUTracker()

// runtimeSampler 以固定间隔采集进程指标，并在滚动窗口内保留有界历史。
// 所有公开方法可被多个协程并发调用。
type runtimeSampler struct {
	interval time.Duration
	mu       sync.RWMutex
	samples  []RuntimeSample
}

func newRuntimeSampler(interval time.Duration) *runtimeSampler {
	return &runtimeSampler{interval: interval, samples: make([]RuntimeSample, 0, maxRuntimeSamples)}
}

// sampleOnce 采集一次并追加到滚动窗口，按时间和数量双重裁剪。
func (rs *runtimeSampler) sampleOnce() {
	s := processSample()
	latest := RuntimeSample{
		At:           time.UnixMilli(s.At),
		CPUPercent:   s.CPU,
		HeapAlloc:    s.Heap,
		Goroutines:   s.Goroutines,
		GCCount:      s.GC,
		GCPauseTotal: s.Pause,
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.samples = append(rs.samples, latest)
	cutoff := latest.At.Add(-runtimeWindow)
	n := 0
	for n < len(rs.samples) && rs.samples[n].At.Before(cutoff) {
		n++
	}
	if n > 0 {
		copy(rs.samples, rs.samples[n:])
		rs.samples = rs.samples[:len(rs.samples)-n]
	}
	if len(rs.samples) > maxRuntimeSamples {
		extra := len(rs.samples) - maxRuntimeSamples
		copy(rs.samples, rs.samples[extra:])
		rs.samples = rs.samples[:maxRuntimeSamples]
	}
}

// Latest 返回最近一次采样；尚未采样时返回零值。
func (rs *runtimeSampler) Latest() RuntimeSample {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	if len(rs.samples) == 0 {
		return RuntimeSample{}
	}
	return rs.samples[len(rs.samples)-1]
}

// History 返回滚动窗口内样本的副本，调用方可安全并发读取。
func (rs *runtimeSampler) History() []RuntimeSample {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	if len(rs.samples) == 0 {
		return nil
	}
	return append([]RuntimeSample(nil), rs.samples...)
}

// run 按间隔采样直到 ctx 取消；取消后协程立即退出，不遗留后台任务。
func (rs *runtimeSampler) run(ctx context.Context) {
	ticker := time.NewTicker(rs.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rs.sampleOnce()
		}
	}
}

func dashboard() map[string]any {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	summary := map[string]any{
		"go_version": runtime.Version(), "goroutines": runtime.NumGoroutine(),
		"heap_alloc_bytes": mem.HeapAlloc, "heap_inuse_bytes": mem.HeapInuse,
		"gc_count": mem.NumGC, "gc_pause_total_ns": mem.PauseTotalNs,
		"cpu_percent": processSample().CPU,
	}
	// 构建参数可能包含私有配置，仅选取版本与源码修订号。
	if info, ok := debug.ReadBuildInfo(); ok {
		summary["version"] = info.Main.Version
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				summary["revision"] = setting.Value
			}
		}
	}
	return summary
}

type stackGroup struct {
	Functions string `json:"functions"`
	Count     int    `json:"count"`
}

func stackSummary() map[string]any {
	// 只提取函数名，避免泄露源码路径、地址和调用参数。
	records := make([]runtime.StackRecord, min(runtime.NumGoroutine()+32, 4096))
	n, ok := runtime.GoroutineProfile(records)
	if !ok {
		return map[string]any{"goroutines": n, "truncated": true}
	}
	counts := make(map[string]int)
	for _, record := range records[:n] {
		frames := runtime.CallersFrames(record.Stack())
		var names []string
		for len(names) < 5 {
			frame, more := frames.Next()
			names = append(names, frame.Function)
			if !more {
				break
			}
		}
		counts[strings.Join(names, " <- ")]++
	}
	groups := make([]stackGroup, 0, len(counts))
	for functions, count := range counts {
		groups = append(groups, stackGroup{Functions: functions, Count: count})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Count > groups[j].Count })
	return map[string]any{"goroutines": n, "groups": groups[:min(12, len(groups))], "truncated": len(groups) > 12}
}
