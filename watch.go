package monitoring

import (
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// 候选与阶段分别设上限，避免稀有错误或长调用产生无界记录。
const (
	maxCandidates = 1000
	maxStages     = 16
)

type observation struct {
	point    string
	stages   map[string]bool
	deadline time.Time
	started  atomic.Uint32
	results  chan callResult
}

type stage struct {
	Name     string `json:"name"`
	Duration int64  `json:"duration_us"`
}

type callResult struct {
	ID        uint32  `json:"id"`
	Point     string  `json:"point"`
	Result    string  `json:"result"`
	Total     int64   `json:"total_us"`
	Stages    []stage `json:"stages,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
}

// Call 表示一次可跨协程传递的调用。未启用相关观察时为 nil，仍可调用 Step 和 End。
type Call struct {
	mu          sync.Mutex
	session     *observation
	start, last time.Time
	result      callResult
	web         *webDashboard
	webID       uint64 // 网页记录使用独立序号，避免与 Unix 观察会话混淆
	stages      map[string]bool
	report      *taskReport
	reportErr   error // 报告未能接管本次调用时，供 Report 返回
}

// Begin 开始一次预注册调用。看板统计所有注册调用，Unix 观察会话另受时间和数量限制。
func (s *Server) Begin(point string) *Call {
	if s == nil {
		return nil
	}
	session := s.active.Load()
	web := s.web.Load()
	reports := s.reports.Load()
	if reports != nil && reports.point != point {
		reports = nil
	}
	if session == nil && web == nil && reports == nil {
		return nil
	}
	allowed, registered := s.points[point]
	if !registered {
		return nil
	}
	now := time.Now()
	var id uint32
	if session != nil && session.point == point && now.Before(session.deadline) && session.started.Load() < maxCandidates {
		id = session.started.Add(1)
	}
	if id == 0 || id > maxCandidates {
		session = nil
	}
	if session == nil && web == nil && reports == nil {
		return nil
	}
	c := &Call{session: session, start: now, last: now, result: callResult{ID: id, Point: point}, web: web}
	if web != nil {
		c.webID = web.begin(point, now)
	}
	if reports != nil {
		c.report, c.reportErr = reports.begin(now)
	}
	if web != nil || c.report != nil {
		c.stages = allowed
	} else if session == nil {
		if c.reportErr == nil {
			return nil
		}
		// 保留调用对象，让调用方在 End 后仍可通过 Report 得知导出失败。
		c.stages = allowed
	} else {
		c.stages = session.stages
	}
	return c
}

// Step 标记一个阶段结束，记录自上个有效标记以来的耗时。只接受已注册的阶段名。
func (c *Call) Step(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stages[name] {
		return
	}
	if len(c.result.Stages) >= maxStages {
		c.result.Truncated = true
		return
	}
	now := time.Now()
	var sample webSample
	if c.report != nil {
		// 读数与阶段时间同时取得，避免等待报告锁时把后续耗时算进本阶段。
		sample = processSample()
	}
	c.result.Stages = append(c.result.Stages, stage{Name: name, Duration: now.Sub(c.last).Microseconds()})
	c.last = now
	if c.report != nil {
		c.report.mark(now, sample)
	}
	if c.web != nil {
		c.web.update(c.webID, c.result)
	}
}

// End 只记录首次结束时的错误状态，不访问错误内容。启用报告后同步写入文件，用 Report 获取结果。
func (c *Call) End(err error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	session := c.session
	if c.result.Result != "" {
		return
	}
	c.session = nil
	c.stages = nil
	end := time.Now()
	var endSample webSample
	if c.report != nil {
		// 报告总耗时止于 End 入口，结束读数也在此刻取得，不包含后续投递和写盘。
		endSample = processSample()
	}
	c.result.Total = end.Sub(c.start).Microseconds()
	c.result.Result = "ok"
	if err != nil {
		c.result.Result = "error"
	}
	if c.web != nil {
		c.web.update(c.webID, c.result)
		c.web = nil
	}
	if session != nil {
		// watch 仅输出终态，保留原始阶段供报告使用。先投递再写盘，避免影响观察窗口。
		result := c.result
		if session.stages == nil {
			result.Stages = nil
			result.Truncated = false
		}
		session.results <- result
	}
	if c.report != nil {
		c.report.finish(c.result, end, endSample)
	}
}

// watch 输出终态与总耗时，trace 还记录各阶段耗时。
func (s *Server) watch(out *json.Encoder, fields []string) {
	point := fields[1]
	stages, ok := s.points[point]
	if !ok {
		out.Encode("unknown point")
		return
	}
	args := fields[2:]
	duration, durationErr := time.ParseDuration(args[0])
	limit, limitErr := strconv.Atoi(args[1])
	var minimum time.Duration
	var filterErr error
	if args[2] != "all" && args[2] != "errors" {
		minimum, filterErr = time.ParseDuration(args[2])
	}
	if durationErr != nil || duration <= 0 || duration > time.Minute || limitErr != nil || limit < 1 || limit > 50 ||
		filterErr != nil || minimum < 0 || minimum > duration || minimum%time.Microsecond != 0 {
		out.Encode("invalid watch arguments")
		return
	}
	session := &observation{point: point, deadline: time.Now().Add(duration), results: make(chan callResult, maxCandidates)}
	if fields[0] == "trace" {
		session.stages = stages
	}
	if !s.active.CompareAndSwap(nil, session) {
		out.Encode("watch busy")
		return
	}
	defer s.active.Store(nil)
	timer := time.NewTimer(time.Until(session.deadline))
	defer timer.Stop()
	if out.Encode("watching") != nil {
		return
	}
	emitted := 0
	for completed := 0; completed < maxCandidates; completed++ {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			out.Encode("timeout")
			return
		case result := <-session.results:
			if !time.Now().Before(session.deadline) {
				out.Encode("timeout")
				return
			}
			if args[2] == "errors" && result.Result != "error" {
				continue
			}
			if result.Total < minimum.Microseconds() {
				continue
			}
			if out.Encode(result) != nil {
				return
			}
			emitted++
			if emitted == limit {
				return
			}
		}
	}
	out.Encode("candidate limit")
}
