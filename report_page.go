package monitoring

import (
	"fmt"
	"strings"
	"time"
)

// 模板只接收观察点、耗时和进程指标，避免带入路径、业务参数及错误内容。
type reportPage struct {
	Point, Start, End, Total, Tail string
	Failed, Truncated, Compressed  bool
	Stages                         []reportStage
	Metrics                        []reportMetric
	Samples                        int
}

type reportStage struct {
	Name, Duration, Share string
	Percent               float64
}

type reportMetric struct {
	Name, Unit, Start, End, Delta, Note string
	Points                              string // 按实际时间间隔生成的 SVG 坐标
	LastY                               float64
}

func reportDuration(us int64) string {
	switch {
	case us < 1000:
		return fmt.Sprintf("%d µs", us)
	case us < 1e6:
		return fmt.Sprintf("%.2f ms", float64(us)/1e3)
	case us < 60e6:
		return fmt.Sprintf("%.2f s", float64(us)/1e6)
	default:
		return (time.Duration(us) * time.Microsecond).Round(time.Millisecond).String()
	}
}

func newReportPage(result callResult, start, end time.Time, samples []reportSample) reportPage {
	const stamp = "2006-01-02 15:04:05.000000 -07:00"
	page := reportPage{Point: result.Point, Start: start.Format(stamp), End: end.Format(stamp), Total: reportDuration(result.Total),
		Failed: result.Result == "error", Truncated: result.Truncated, Samples: len(samples)}
	var marked int64
	for _, s := range result.Stages {
		percent := 100 * float64(s.Duration) / float64(max(1, result.Total))
		share := fmt.Sprintf("%.1f%%", percent)
		if percent > 0 && percent < 0.05 {
			share = "<0.1%"
		}
		// 展示宽度封顶，文字占比仍保留实际值，便于发现微秒取整造成的合计偏差。
		page.Stages = append(page.Stages, reportStage{s.Name, reportDuration(s.Duration), share, min(percent, 100)})
		marked += s.Duration
	}
	if marked < result.Total && len(result.Stages) > 0 {
		page.Tail = reportDuration(result.Total - marked)
	}
	heap := chartMetric(samples, "堆内存", "MiB", 2, func(s webSample) float64 { return float64(s.Heap) / (1 << 20) })
	routines := chartMetric(samples, "Goroutine", "个", 0, func(s webSample) float64 { return float64(s.Goroutines) })
	gc := chartMetric(samples, "GC 次数", "次", 0, func(s webSample) float64 { return float64(s.GC) })
	cpu := chartMetric(samples, "CPU 利用率", "%", 1, func(s webSample) float64 { return s.CPU })
	pause := samples[len(samples)-1].Pause - samples[0].Pause
	gc.Note = fmt.Sprintf("期间暂停 %.2f ms", float64(pause)/1e6)
	page.Metrics = []reportMetric{heap, routines, gc, cpu}
	return page
}

func chartMetric(samples []reportSample, name, unit string, digits int, value func(webSample) float64) reportMetric {
	last := samples[len(samples)-1]
	first, final := value(samples[0].webSample), value(last.webSample)
	low, high := first, first
	for _, s := range samples {
		v := value(s.webSample)
		low, high = min(low, v), max(high, v)
	}
	metric := reportMetric{Name: name, Unit: unit, Start: fmt.Sprintf("%.*f", digits, first), End: fmt.Sprintf("%.*f", digits, final),
		Delta: fmt.Sprintf("%+.*f", digits, final-first), Note: fmt.Sprintf("采样峰值 %.*f %s", digits, high, unit)}
	// 固定值画水平线，按单调时钟的时间差绘制，极短调用仍能显示两个端点。
	var points strings.Builder
	if len(samples) == 1 {
		// 零耗时调用只有首尾重合的一个读数，用水平线表达“期间无变化”。
		points.WriteString("0.00,50.00 300.00,50.00 ")
		return reportMetric{Name: name, Unit: unit, Start: fmt.Sprintf("%.*f", digits, first), End: fmt.Sprintf("%.*f", digits, final),
			Delta: fmt.Sprintf("%+.*f", digits, final-first), Note: fmt.Sprintf("采样峰值 %.*f %s", digits, high, unit),
			Points: points.String(), LastY: 50}
	}
	for i, s := range samples {
		x := 300 * float64(i) / float64(len(samples)-1)
		if last.elapsed > 0 {
			x = 300 * float64(s.elapsed) / float64(last.elapsed)
		}
		y := 50.0
		if high > low {
			y = 90 - 80*(value(s.webSample)-low)/(high-low)
		}
		fmt.Fprintf(&points, "%.2f,%.2f ", x, y)
		metric.LastY = y
	}
	metric.Points = points.String()
	return metric
}
