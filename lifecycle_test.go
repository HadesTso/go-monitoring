package monitoring

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTaskStatusString(t *testing.T) {
	for status, want := range map[TaskStatus]string{
		StatusUnknown: "unknown", StatusRunning: "running", StatusSuccess: "success", StatusFailed: "failed",
	} {
		if got := status.String(); got != want {
			t.Fatalf("%d: %q != %q", status, got, want)
		}
	}
}

func TestCallStatusTransitions(t *testing.T) {
	var absent *Call
	if got := absent.Status(); got != StatusUnknown {
		t.Fatal("nil 调用应为 unknown:", got)
	}

	s := local(t)
	startDashboard(t, s) // 空闲 Server 的 Begin 返回 nil，需启用一种跟踪入口
	call := s.Begin("job")
	if got := call.Status(); got != StatusRunning {
		t.Fatal("End 前应为 running:", got)
	}
	// 重复 End 只保留首次状态，且不访问错误内容。
	call.End(errors.New("private-detail"))
	call.End(nil)
	if got := call.Status(); got != StatusFailed {
		t.Fatal("首次 End(err) 后应为 failed:", got)
	}

	ok := s.Begin("job")
	ok.Step("parse")
	ok.End(nil)
	ok.End(errors.New("private-late"))
	if got := ok.Status(); got != StatusSuccess {
		t.Fatal("首次 End(nil) 后应为 success:", got)
	}
}

func TestCallsRecords(t *testing.T) {
	s := local(t)
	startDashboard(t, s)

	// 未开始时没有记录。
	if records := s.Calls(); len(records) != 0 {
		t.Fatal("初始调用记录非空:", records)
	}

	running := s.Begin("job")
	running.Step("parse")
	time.Sleep(20 * time.Millisecond)
	records := s.Calls()
	if len(records) != 1 {
		t.Fatal("运行中记录数:", len(records))
	}
	got := records[0]
	if got.Status != StatusRunning || got.Point != "job" || got.Duration <= 0 || got.ID == 0 || got.Start.IsZero() {
		t.Fatal("运行中记录错误:", got)
	}
	if len(got.Stages) != 1 || got.Stages[0].Name != "parse" || got.Stages[0].Duration < 0 {
		t.Fatal("阶段记录错误:", got.Stages)
	}

	// 返回值是副本，修改不影响后续查询。
	records[0].Status = StatusUnknown
	records[0].Start = time.Time{}
	records[0].Stages[0].Duration = -1
	again := s.Calls()[0]
	if again.Status != StatusRunning || again.Start.IsZero() || again.Stages[0].Duration < 0 {
		t.Fatal("公开记录与内部状态共享:", again)
	}

	running.End(nil)
	failed := s.Begin("job")
	failed.End(errors.New("private-detail"))
	records = s.Calls()
	if len(records) != 2 || records[0].Status != StatusFailed || records[1].Status != StatusSuccess {
		t.Fatal("终态记录错误:", records)
	}
	if records[0].Duration < 0 || records[1].Duration < 0 {
		t.Fatal("耗时为负:", records)
	}
}

func TestCallsWithoutDashboard(t *testing.T) {
	var absent *Server
	if records := absent.Calls(); records != nil {
		t.Fatal("nil Server 应返回 nil")
	}

	s := local(t)
	if records := s.Calls(); records != nil {
		t.Fatal("未启用看板应返回 nil:", records)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if records := s.Calls(); records != nil {
		t.Fatal("关闭后应返回 nil:", records)
	}
}

func TestCallsConcurrent(t *testing.T) {
	s := local(t)
	startDashboard(t, s)

	const workers, perWorker = 8, 50
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_ = s.Calls() // 与 Begin/Step/End 并发读取
		}
	}()

	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				call := s.Begin("job")
				call.Step("parse")
				call.Step("write")
				if (worker+i)%3 == 0 {
					call.End(errors.New("private-detail"))
				} else {
					call.End(nil)
				}
				call.End(nil) // 重复结束不影响状态
			}
		}(worker)
	}
	wg.Wait()
	<-done

	records := s.Calls()
	if len(records) != callLimit {
		t.Fatal("记录数超出环形缓冲:", len(records))
	}
	for _, record := range records {
		if record.Status != StatusSuccess && record.Status != StatusFailed {
			t.Fatal("残留运行中记录:", record)
		}
		if record.Duration < 0 || len(record.Stages) != 2 {
			t.Fatal("记录内容错误:", record)
		}
	}
}
