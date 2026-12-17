package monitoring

import "time"

// TaskStatus 是一次任务调用的状态。零值 StatusUnknown 表示未观察或尚未开始。
// 该类型只用于公开读取；内部与 Unix/Web 输出仍使用兼容 v0.3.0 的字符串。
type TaskStatus uint8

const (
	StatusUnknown TaskStatus = iota // 未观察、未开始或无效调用
	StatusRunning                   // 已 Begin，尚未 End
	StatusSuccess                   // End(nil)
	StatusFailed                    // End(err)
)

// String 返回稳定的小写状态名，便于日志与示例输出。
func (s TaskStatus) String() string {
	switch s {
	case StatusRunning:
		return "running"
	case StatusSuccess:
		return "success"
	case StatusFailed:
		return "failed"
	default:
		return "unknown"
	}
}

func statusFromWire(result string) TaskStatus {
	switch result {
	case "running":
		return StatusRunning
	case "ok":
		return StatusSuccess
	case "error":
		return StatusFailed
	default:
		return StatusUnknown
	}
}

// StageRecord 是生命周期记录中一个已注册阶段的耗时。
type StageRecord struct {
	Name     string
	Duration time.Duration
}

// CallRecord 是一次任务调用的公开生命周期记录。它是对内部记录的拷贝，
// 调用方可安全并发读取并长期持有，不与看板共享状态。
type CallRecord struct {
	ID        uint64        // 看板内单调递增的调用序号
	Point     string        // 已注册的观察点
	Status    TaskStatus    // running / success / failed
	Start     time.Time     // Begin 时刻
	Duration  time.Duration // 已完成时为总耗时，运行中时为截至查询时刻的耗时
	Stages    []StageRecord // 最多 16 个阶段，按 Step 顺序
	Truncated bool          // 阶段数超过上限
}

// Status 返回本次调用的状态。Begin 之后、End 之前为 StatusRunning；
// nil 调用返回 StatusUnknown。可被多个协程并发调用。
func (c *Call) Status() TaskStatus {
	if c == nil {
		return StatusUnknown
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.result.Result == "" { // Begin 之后、End 之前尚未写入终态
		return StatusRunning
	}
	return statusFromWire(c.result.Result)
}

// Calls 返回看板记录的最近调用生命周期快照，按开始时间从新到旧，
// 最多 100 条。运行中的调用其 Duration 为查询时刻的实时耗时。
// 未启用看板、看板已关闭或 Server 为 nil 时返回 nil。
// 返回值是副本，可安全并发读取；返回的切片与元素不与内部环形缓冲区共享。
func (s *Server) Calls() []CallRecord {
	if s == nil {
		return nil
	}
	web := s.web.Load()
	if web == nil {
		return nil
	}
	snap := web.snapshot()
	records := make([]CallRecord, 0, len(snap.Calls))
	for _, call := range snap.Calls {
		stageRecords := make([]StageRecord, 0, len(call.Stages))
		for _, stage := range call.Stages {
			stageRecords = append(stageRecords, StageRecord{Name: stage.Name, Duration: time.Duration(stage.Duration) * time.Microsecond})
		}
		records = append(records, CallRecord{
			ID:        call.ID,
			Point:     call.Point,
			Status:    statusFromWire(call.Result),
			Start:     time.UnixMilli(call.Start),
			Duration:  time.Duration(call.Total) * time.Microsecond,
			Stages:    stageRecords,
			Truncated: call.Truncated,
		})
	}
	return records
}
