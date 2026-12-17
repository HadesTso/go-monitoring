package monitoring

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed web/report.html
var reportHTML string

type reporter struct {
	point, dir string
	directory  os.FileInfo // 拒绝在任务执行期间被替换的输出目录
	page       *template.Template
	mu         sync.Mutex // 同名并发调用共享周期采样，文件写入在锁外进行
	active     map[*taskReport]struct{}
}

const (
	reportInterval   = 500 * time.Millisecond
	maxActiveReports = 100
)

type taskReport struct {
	owner         *reporter
	start         time.Time
	samples       []reportSample
	ticks, stride uint64
	path          string
	err           error
}

type reportSample struct {
	elapsed time.Duration // 使用单调时钟定位，避免系统校时扭曲横轴
	webSample
}

// EnableReport 为一个已注册的观察点启用自动报告。请在 Begin 前配置一次，
// 目录不存在时以 0700 创建。每次 End 同步生成独立文件，无需启动 Web 看板。
func (s *Server) EnableReport(point, dir string) error {
	if s == nil || s.ctx == nil {
		return errors.New("monitoring: server not started")
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.ctx.Err() != nil {
		return errors.New("monitoring: server closed")
	}
	if s.reports.Load() != nil {
		return errors.New("monitoring: report already enabled")
	}
	if _, ok := s.points[point]; !ok || strings.TrimSpace(dir) == "" {
		return errors.New("monitoring: registered point and report directory required")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	page, err := template.New("report").Parse(reportHTML)
	if err != nil {
		return err
	}
	directory, err := prepareReportDir(path, filepath.Dir(s.Socket()))
	if err != nil {
		return err
	}
	r := &reporter{dir: path, directory: directory, point: point, page: page, active: make(map[*taskReport]struct{})}
	s.reports.Store(r)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		r.sample(s.ctx)
	}()
	return nil
}

// 套接字目录在 Close 时删除。先检查已有父目录，防止经符号链接在其中创建文件。
func prepareReportDir(path, private string) (os.FileInfo, error) {
	socketDir, err := os.Stat(private)
	if err != nil {
		return nil, err
	}
	for parent := path; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err == nil && os.SameFile(info, socketDir) {
			return nil, errors.New("monitoring: report directory inside socket directory")
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	return os.Stat(path)
}

// Report 返回首次 End 自动生成的绝对路径或导出错误。
// 未启用或尚未结束时返回空路径和 nil，并发调用达到上限时返回错误。
func (c *Call) Report() (string, error) {
	if c == nil {
		return "", nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.report == nil {
		return "", c.reportErr
	}
	return c.report.path, c.report.err
}

func (r *reporter) sample(ctx context.Context) {
	ticker := time.NewTicker(reportInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			r.mu.Lock()
			r.active = nil
			r.mu.Unlock()
			return
		case <-ticker.C:
			r.mu.Lock()
			if len(r.active) > 0 {
				sample := processSample()
				now := time.Now()
				for task := range r.active {
					task.record(now, sample, false)
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *reporter) begin(now time.Time) (*taskReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return nil, errors.New("monitoring: report closed")
	}
	if len(r.active) >= maxActiveReports {
		return nil, errors.New("monitoring: too many active reports")
	}
	task := &taskReport{owner: r, start: now, stride: 1}
	task.record(now, processSample(), true)
	r.active[task] = struct{}{}
	return task, nil
}

func (t *taskReport) mark(now time.Time, sample webSample) {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	t.record(now, sample, true)
}

// 开始、阶段和结束均取样，亚秒任务也有首尾读数。长任务隔点压缩以保留完整时间跨度。
func (t *taskReport) record(now time.Time, sample webSample, boundary bool) {
	elapsed := now.Sub(t.start)
	n := len(t.samples)
	if !boundary {
		t.ticks++
		if t.ticks%t.stride != 0 {
			return
		}
	}
	// 周期采样可能在 Step 或 End 等待锁时抢先写入。
	for n > 0 && elapsed <= t.samples[n-1].elapsed {
		n--
	}
	t.samples = t.samples[:n]
	if len(t.samples) == sampleLimit {
		for i := 0; i < sampleLimit; i += 2 {
			t.samples[i/2] = t.samples[i]
		}
		t.samples = t.samples[:(sampleLimit+1)/2]
		t.stride *= 2
	}
	t.samples = append(t.samples, reportSample{elapsed, sample})
}

func (t *taskReport) finish(result callResult, end time.Time, sample webSample) {
	r := t.owner
	r.mu.Lock()
	delete(r.active, t)
	t.record(end, sample, true)
	r.mu.Unlock()
	page := newReportPage(result, t.start, end, t.samples)
	page.Compressed = t.stride > 1
	t.path, t.err = r.write(page, t.start)
	t.samples = nil
	t.owner = nil
}

func (r *reporter) write(page reportPage, start time.Time) (string, error) {
	var body bytes.Buffer
	if err := r.page.Execute(&body, page); err != nil {
		return "", err
	}
	current, err := os.Stat(r.dir)
	if err != nil {
		return "", err
	}
	if !os.SameFile(current, r.directory) {
		return "", errors.New("monitoring: report directory replaced")
	}
	// 白名单标识符不能包含分隔符。CreateTemp 用排他创建和随机后缀隔离并发、跨进程同名任务。
	f, err := os.CreateTemp(r.dir, "go-monitoring-"+r.point+"-"+start.Format("20060102-150405")+"-*.html")
	if err != nil {
		return "", err
	}
	if _, err = body.WriteTo(f); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}
