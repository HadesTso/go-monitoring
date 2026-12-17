package monitoring

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func local(t *testing.T) *Server {
	t.Helper()
	s, err := Start(map[string][]string{"job": {"parse", "write"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func command(t *testing.T, s *Server, cmd string) *bufio.Reader {
	t.Helper()
	c, err := net.DialTimeout("unix", s.Socket(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := fmt.Fprintln(c, cmd); err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(c)
}

func line(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	value, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, "private-") {
		t.Fatal("泄露原始数据")
	}
	return strings.TrimSpace(value)
}

func observe(t *testing.T, s *Server, cmd string) *bufio.Reader {
	t.Helper()
	r := command(t, s, cmd)
	if v := line(t, r); v != `"watching"` {
		t.Fatal(v)
	}
	return r
}

func eof(t *testing.T, r *bufio.Reader) {
	t.Helper()
	if _, err := r.ReadByte(); err != io.EOF {
		t.Fatalf("预期结束，实际 %v", err)
	}
}

func TestIdleAndRuntime(t *testing.T) {
	s := local(t)
	for _, srv := range []*Server{nil, s} {
		if n := testing.AllocsPerRun(100, func() {
			call := srv.Begin("job")
			if call != nil {
				t.Fatal("意外采样")
			}
			call.Step("parse")
			call.End(nil)
		}); n != 0 {
			t.Fatal(n)
		}
	}
	dir := filepath.Dir(s.Socket())
	if stat, err := os.Stat(dir); err != nil || stat.Mode().Perm() != 0700 {
		t.Fatal("目录权限异常", err)
	}
	for cmd, required := range map[string][]string{"dashboard": {"go_version", "goroutines", "heap_alloc_bytes", "gc_count"}, "stack": {"groups", "goroutines"}} {
		data := line(t, command(t, s, cmd))
		var fields map[string]any
		if err := json.Unmarshal([]byte(data), &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range required {
			if fields[key] == nil {
				t.Fatal(key)
			}
		}
		if strings.Contains(data, ".go:") || strings.Contains(data, "0x") {
			t.Fatal("泄露原始栈")
		}
	}
	r := observe(t, s, "watch job 1m 2 all")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	eof(t, r)
	if _, err := os.Stat(dir); !os.IsNotExist(err) || s.Begin("job") != nil {
		t.Fatal("关闭后仍有诊断资源")
	}
}

func TestObserveAcrossWorkers(t *testing.T) {
	s := local(t)
	r := observe(t, s, "trace job 2s 2 all")
	if s.Begin("private-unknown") != nil {
		t.Fatal("未知观察点")
	}
	if v := line(t, command(t, s, "watch job 1s 1 all")); v != `"watch busy"` {
		t.Fatal(v)
	}
	for _, outcome := range []string{"ok", "error"} {
		c := s.Begin("job")
		c.Step("parse")
		c.Step("private-unknown")
		go func(call *Call, failed bool) {
			call.Step("write")
			if failed {
				call.End(errors.New("private-detail"))
			}
			call.End(nil)
		}(c, outcome == "error")
		var result callResult
		if err := json.Unmarshal([]byte(line(t, r)), &result); err != nil {
			t.Fatal(err)
		}
		if result.Result != outcome || result.Point != "job" || len(result.Stages) != 2 || result.Stages[0].Name != "parse" || result.Stages[1].Name != "write" {
			t.Fatal(result)
		}
	}
	eof(t, r)
}

func TestTimeoutFiltersAndLimits(t *testing.T) {
	s := local(t)
	for _, args := range []string{"61s 1 all", "1s 51 errors", "0s 1 all", "1s 1 private-input"} {
		if line(t, command(t, s, "watch job "+args)) != `"invalid watch arguments"` {
			t.Fatal(args)
		}
	}
	r := observe(t, s, "watch job 100ms 1 all")
	old := s.Begin("job")
	if line(t, r) != `"timeout"` {
		t.Fatal("未超时")
	}
	eof(t, r)
	r = observe(t, s, "watch job 2s 1 errors")
	old.End(errors.New("private-old"))
	s.Begin("job").End(nil)
	failed := s.Begin("job")
	failed.Step("parse")
	failed.End(errors.New("private-detail"))
	if v := line(t, r); !strings.Contains(v, `"id":2`) || strings.Contains(v, "stages") || !strings.Contains(v, "error") {
		t.Fatal(v)
	}
	eof(t, r)
	r = observe(t, s, "trace job 2s 1 20ms")
	s.Begin("job").End(nil)
	slow := s.Begin("job")
	for i := 0; i <= maxStages; i++ {
		slow.Step("parse")
	}
	time.Sleep(25 * time.Millisecond)
	slow.End(nil)
	var result callResult
	if err := json.Unmarshal([]byte(line(t, r)), &result); err != nil || !result.Truncated || result.ID != 2 || len(result.Stages) != maxStages || result.Total < 20000 {
		t.Fatal(result, err)
	}
	eof(t, r)
	r = observe(t, s, "watch job 3s 1 errors")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 150; j++ {
				s.Begin("job").End(nil)
			}
		}()
	}
	wg.Wait()
	if line(t, r) != `"candidate limit"` {
		t.Fatal("候选上限错误")
	}
	eof(t, r)
}
