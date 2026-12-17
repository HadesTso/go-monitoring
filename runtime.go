package monitoring

import (
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
)

func dashboard() map[string]any {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	summary := map[string]any{
		"go_version": runtime.Version(), "goroutines": runtime.NumGoroutine(),
		"heap_alloc_bytes": mem.HeapAlloc, "heap_inuse_bytes": mem.HeapInuse,
		"gc_count": mem.NumGC, "gc_pause_total_ns": mem.PauseTotalNs,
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
	// 只提取函数名，避免原始文本栈带出地址、文件路径和调用参数。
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
