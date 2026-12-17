package monitoring

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func startDashboard(t *testing.T, s *Server) string {
	t.Helper()
	addr, err := s.StartWeb(0)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "0" {
		t.Fatal(addr, err)
	}
	return addr
}

func TestWebLocalAndClose(t *testing.T) {
	s := local(t)
	if s.web.Load() != nil || s.Begin("job") != nil {
		t.Fatal("默认启动了看板")
	}
	if _, err := s.StartWeb(65536); err == nil {
		t.Fatal("端口校验失败")
	}
	addr := startDashboard(t, s)
	if _, err := s.StartWeb(0); err == nil {
		t.Fatal("重复启动")
	}
	for _, tc := range []struct {
		path, header, value string
		want                int
	}{
		{"", "", "", 200}, {"dashboard.css", "", "", 200}, {"dashboard.js", "", "", 200},
		{"api/snapshot", "", "", 403}, {"api/snapshot", "X-Monitoring", "dashboard", 200},
		{"", "Origin", "https://example.org", 403}, {"", "Sec-Fetch-Site", "cross-site", 403},
		{"api/snapshot", "Host", "example.org", 403}, {"watch.go", "", "", 404},
	} {
		req, err := http.NewRequest(http.MethodGet, addr+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.header == "Host" {
			req.Host = tc.value
			req.Header.Set("X-Monitoring", "dashboard")
		} else if tc.header != "" {
			req.Header.Set(tc.header, tc.value)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.want || res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%+v: %d %v", tc, res.StatusCode, err)
		}
		if tc.path == "api/snapshot" && tc.want == 200 {
			var snap webSnapshot
			if err = json.Unmarshal(body, &snap); err != nil || len(snap.Samples) == 0 || len(snap.Calls) != 0 {
				t.Fatal("初始快照错误", err)
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartWeb(0); err == nil || s.Begin("job") != nil {
		t.Fatal("已关闭的服务仍可用")
	}
	if conn, err := net.DialTimeout("tcp", strings.TrimSuffix(strings.TrimPrefix(addr, "http://"), "/"), time.Second); err == nil {
		conn.Close()
		t.Fatal("端口未释放")
	}
}

func TestWebAndUnixObservation(t *testing.T) {
	s := local(t)
	startDashboard(t, s)
	web := s.web.Load()
	if s.Begin("private-point") != nil {
		t.Fatal("未知任务被记录")
	}
	r := observe(t, s, "watch job 3s 1 errors")
	first := s.Begin("job")
	first.Step("parse")
	first.Step("private-stage")
	running := web.snapshot()
	if running.Running != 1 || len(running.Calls[0].Stages) != 1 || running.Calls[0].Result != "running" {
		t.Fatal("运行状态错误")
	}
	first.End(errors.New("private-error"))
	first.End(nil)
	if v := line(t, r); strings.Contains(v, "stages") || !strings.Contains(v, "error") {
		t.Fatal(v)
	}
	eof(t, r)
	r = observe(t, s, "trace job 3s 1 all")
	second := s.Begin("job")
	second.Step("write")
	second.End(nil)
	if v := line(t, r); !strings.Contains(v, "write") {
		t.Fatal(v)
	}
	snap := web.snapshot()
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "private-") || snap.Running != 0 || snap.Failed != 1 || snap.Success != 1 || len(snap.Calls[1].Stages) != 1 {
		t.Fatal("观察结果错误")
	}
}

func TestWebBoundedConcurrentCalls(t *testing.T) {
	s := local(t)
	startDashboard(t, s)
	web := s.web.Load()
	old := s.Begin("job")
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				call := s.Begin("job")
				for j := 0; j <= maxStages; j++ {
					call.Step("parse")
				}
				call.End(nil)
			}
		}()
	}
	for i := 0; i < 10; i++ {
		_, _ = json.Marshal(web.snapshot())
	}
	wg.Wait()
	old.End(errors.New("late error"))
	snap := web.snapshot()
	if len(snap.Calls) != callLimit || snap.Running != 0 || snap.Failed != 1 || snap.Success != 400 {
		t.Fatal("环形缓冲区计数错误")
	}
	for _, call := range snap.Calls {
		if call.Result != "ok" || len(call.Stages) != maxStages || !call.Truncated {
			t.Fatal("迟到事件覆盖新调用或阶段超限")
		}
	}
}

func TestWebStartCloseRace(t *testing.T) {
	for i := 0; i < 10; i++ {
		s := local(t)
		done := make(chan struct{})
		go func() { defer close(done); _, _ = s.StartWeb(0) }()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		<-done
		if s.web.Load() != nil {
			t.Fatal("关闭后仍采样")
		}
	}
}
