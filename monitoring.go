// Package monitoring 按需观察 Go 运行时及预先注册的调用，可通过本机 Unix 套接字、
// Web 看板或任务结束后的离线 HTML 报告输出。导入包本身不会监听或采样。
package monitoring

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Server 管理一个私有套接字和一个观察会话。请使用 Start 创建，关闭后可安全调用 Begin。
type Server struct {
	listener    net.Listener
	points      map[string]map[string]bool // 启动时复制白名单，避免受调用方后续修改影响
	active      atomic.Pointer[observation]
	web         atomic.Pointer[webDashboard] // 未启用时保持空指针，避免后台采样
	reports     atomic.Pointer[reporter]
	lifecycleMu sync.Mutex // 串行化看板、报告启动与服务关闭
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	once        sync.Once
	closeErr    error
}

// Start 显式开启本机监听。points 的键是观察点名，值是允许输出的阶段名。
// 名称仅使用固定标识符。传入 nil 可仅使用 dashboard 和 stack。
func Start(points map[string][]string) (*Server, error) {
	allowed := make(map[string]map[string]bool, len(points))
	for point, stages := range points {
		if !validName(point) {
			return nil, errors.New("monitoring: invalid point name")
		}
		allowed[point] = make(map[string]bool, len(stages))
		for _, stage := range stages {
			if !validName(stage) {
				return nil, errors.New("monitoring: invalid stage name")
			}
			allowed[point][stage] = true
		}
	}
	// 原子创建 0700 目录，避免共享固定路径或 TCP 端口。
	dir, err := os.MkdirTemp("", "go-monitoring-")
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "diag.sock"))
	if err != nil {
		os.Remove(dir)
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{listener: listener, points: allowed, ctx: ctx, cancel: cancel}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

func validName(name string) bool {
	if len(name) < 1 || len(name) > 48 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-') {
			return false
		}
	}
	return true
}

// Socket 返回本进程的本机套接字路径。
func (s *Server) Socket() string { return s.listener.Addr().String() }

// Close 终止观察并等待监听和客户端协程退出，重复调用安全。
func (s *Server) Close() error {
	if s == nil || s.listener == nil {
		return nil
	}
	s.once.Do(func() {
		s.lifecycleMu.Lock()
		s.cancel()
		s.reports.Store(nil)
		if web := s.web.Swap(nil); web != nil {
			s.closeErr = web.http.Close()
		}
		s.lifecycleMu.Unlock()
		s.closeErr = errors.Join(s.closeErr, s.listener.Close())
		s.wg.Wait()
		s.closeErr = errors.Join(s.closeErr, os.Remove(filepath.Dir(s.Socket())))
	})
	return s.closeErr
}

func (s *Server) serve() {
	defer s.wg.Done()
	// 观察期间仍允许查询概况，限制慢客户端占用的协程数。
	slots := make(chan struct{}, 4)
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer func() { <-slots }()
				defer conn.Close()
				stop := context.AfterFunc(s.ctx, func() { conn.Close() })
				defer stop()
				s.command(conn)
			}()
		default:
			conn.Close()
		}
	}
}

func (s *Server) command(conn net.Conn) {
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.SetWriteDeadline(time.Now().Add(65 * time.Second))
	line, err := bufio.NewReaderSize(conn, 128).ReadSlice('\n')
	if err != nil {
		return
	}
	out := json.NewEncoder(conn)
	fields := strings.Fields(string(line))
	switch {
	case len(fields) == 1 && fields[0] == "dashboard":
		out.Encode(dashboard())
	case len(fields) == 1 && fields[0] == "stack":
		out.Encode(stackSummary())
	case len(fields) == 5 && (fields[0] == "watch" || fields[0] == "trace"):
		s.watch(out, fields)
	default:
		out.Encode("dashboard | stack | watch/trace <point> <duration> <limit> <all|errors|min-duration>")
	}
}
