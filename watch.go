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

// Call 表示一次可跨协程传递的调用。未开启观察时为 nil，仍可调用 Step 和 End。
type Call struct {
	mu          sync.Mutex
	session     *observation
	start, last time.Time
	result      callResult
}

// Begin 开始一次预注册调用。仅当前命中观察点且尚有候选名额时才分配样本。
func (s *Server) Begin(point string) *Call {
	if s == nil {
		return nil
	}
	session := s.active.Load()
	if session == nil || session.point != point || session.started.Load() >= maxCandidates {
		return nil
	}
	now := time.Now()
	id := session.started.Add(1)
	if id > maxCandidates || !now.Before(session.deadline) {
		return nil
	}
	return &Call{session: session, start: now, last: now, result: callResult{ID: id, Point: session.point}}
}

// Step 标记一个阶段结束，记录自上个有效标记以来的耗时。只接受已注册的阶段名。
func (c *Call) Step(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil || !c.session.stages[name] {
		return
	}
	if len(c.result.Stages) >= maxStages {
		c.result.Truncated = true
		return
	}
	now := time.Now()
	c.result.Stages = append(c.result.Stages, stage{Name: name, Duration: now.Sub(c.last).Microseconds()})
	c.last = now
}

// End 仅记录首次结束时的错误状态，不访问错误内容。结果只投递至开始时的会话。
func (c *Call) End(err error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	session := c.session
	if session == nil {
		return
	}
	c.session = nil
	c.result.Total = time.Since(c.start).Microseconds()
	c.result.Result = "ok"
	if err != nil {
		c.result.Result = "error"
	}
	// 每个候选最多产生一条记录，通道容量等于候选上限，客户端不会阻塞调用方。
	session.results <- c.result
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
