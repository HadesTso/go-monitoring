package monitoring

import (
	"bytes"
	"errors"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 原始错误即使包含敏感信息也不能被格式化。
type secretError struct{}

func (secretError) Error() string { panic("unexpected error formatting") }

func readReport(t *testing.T, c *Call, dir string) string {
	t.Helper()
	path, err := c.Report()
	if err != nil || filepath.Dir(path) != dir || filepath.Ext(path) != ".html" {
		t.Fatal(path, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("报告文件权限异常", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, text := range []string{"<h1>job</h1>", "开始", "结束", "总耗时", "堆内存", "Goroutine", "GC 次数", "CPU 利用率", `id="runtime-metrics"`, "整个 Go 进程", "</html>"} {
		if !strings.Contains(html, text) {
			t.Fatal("报告缺少", text)
		}
	}
	for _, text := range []string{"private-", "<script", "src=", "href=", "ZgotmplZ", "NaN", dir} {
		if strings.Contains(html, text) {
			t.Fatal("意外的报告内容", text)
		}
	}
	return html
}

func TestReportShortTask(t *testing.T) {
	s := local(t)
	dir := filepath.Join(t.TempDir(), "private-reports")
	if err := s.EnableReport("job", dir); err != nil {
		t.Fatal(err)
	}
	if s.web.Load() != nil {
		t.Fatal("报告意外启动了 Web 服务")
	}
	good := s.Begin("job")
	if path, err := good.Report(); path != "" || err != nil {
		t.Fatal(path, err)
	}
	good.Step("private-<script>")
	good.Step("parse")
	good.End(nil)
	good.Step("write")
	good.End(secretError{})
	failed := s.Begin("job")
	failed.End(secretError{})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	html := readReport(t, good, dir)
	if !strings.Contains(html, ">成功<") || !strings.Contains(html, "<code>parse</code>") || strings.Contains(html, "<code>write</code>") {
		t.Fatal("首次 End 结果错误")
	}
	html = readReport(t, failed, dir)
	if !strings.Contains(html, ">失败<") || !strings.Contains(html, "没有记录阶段") || strings.Count(html, "<polyline") != 4 || !strings.Contains(html, "300.00,") {
		t.Fatal("无阶段短任务缺少失败状态或起止采样")
	}
	if items, err := os.ReadDir(dir); err != nil || len(items) != 2 {
		t.Fatal(len(items), err)
	}
}

func TestReportConfiguration(t *testing.T) {
	s, err := Start(map[string][]string{"job": nil, "other": nil})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := filepath.Join(t.TempDir(), "reports")
	if s.Begin("job") != nil || s.reports.Load() != nil {
		t.Fatal("默认启用了报告")
	}
	for _, point := range []string{"../job", "<script>", "unknown"} {
		if s.EnableReport(point, dir) == nil {
			t.Fatal(point)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("无效配置产生了文件")
	}
	if s.EnableReport("job", "") == nil || s.EnableReport("job", filepath.Dir(s.Socket())) == nil {
		t.Fatal("接受了无效目录")
	}
	link := filepath.Join(t.TempDir(), "socket")
	if err := os.Symlink(filepath.Dir(s.Socket()), link); err != nil {
		t.Fatal(err)
	}
	if s.EnableReport("job", filepath.Join(link, "reports")) == nil {
		t.Fatal("写入套接字目录")
	}
	if err := s.EnableReport("job", dir); err != nil {
		t.Fatal(err)
	}
	if s.EnableReport("job", dir) == nil || s.Begin("other") != nil {
		t.Fatal("重复或跨任务启用")
	}
	if path, err := s.Begin("other").Report(); path != "" || err != nil {
		t.Fatal(path, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Begin("job") != nil || s.EnableReport("job", dir) == nil {
		t.Fatal("关闭后仍启动报告")
	}
}

func TestReportUnixWebAndWriteFailure(t *testing.T) {
	s := local(t)
	dir := t.TempDir()
	startDashboard(t, s)
	if err := s.EnableReport("job", dir); err != nil {
		t.Fatal(err)
	}
	watch := observe(t, s, "watch job 3s 1 errors")
	c := s.Begin("job")
	c.Step("write")
	c.End(errors.New("private-detail"))
	if raw := line(t, watch); strings.Contains(raw, "stages") || !strings.Contains(raw, "error") {
		t.Fatal(raw)
	}
	eof(t, watch)
	if !strings.Contains(readReport(t, c, dir), "<code>write</code>") {
		t.Fatal("watch 丢失报告阶段")
	}
	trace := observe(t, s, "trace job 3s 1 all")
	next := s.Begin("job")
	next.Step("parse")
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(dir+"-moved", dir)
	next.End(nil)
	if path, err := next.Report(); err == nil || path != "" {
		t.Fatal(path, err)
	}
	if raw := line(t, trace); !strings.Contains(raw, "parse") || !strings.Contains(raw, "ok") {
		t.Fatal(raw)
	}
	snap := s.web.Load().snapshot()
	if snap.Success != 1 || snap.Failed != 1 || snap.Running != 0 || len(snap.Calls[1].Stages) != 1 {
		t.Fatal("报告影响任务状态")
	}
}

func TestReportConcurrent(t *testing.T) {
	s := local(t)
	dir := t.TempDir()
	if err := s.EnableReport("job", dir); err != nil {
		t.Fatal(err)
	}
	calls := make([]*Call, 18)
	var group sync.WaitGroup
	for i := range calls {
		c := s.Begin("job")
		calls[i] = c
		if i%2 == 0 {
			c.Step("parse")
		} else {
			c.Step("write")
		}
		group.Add(2)
		for j := 0; j < 2; j++ {
			go func(c *Call) {
				defer group.Done()
				c.End(nil)
				_, _ = c.Report()
			}(c)
		}
	}
	group.Wait()
	for i, c := range calls {
		html := readReport(t, c, dir)
		if strings.Contains(html, "<code>parse</code>") != (i%2 == 0) || strings.Contains(html, "<code>write</code>") != (i%2 != 0) {
			t.Fatal("不同调用的阶段混入")
		}
	}
	if items, err := os.ReadDir(dir); err != nil || len(items) != len(calls) {
		t.Fatal(len(items), err)
	}
}

func TestReportBoundedTimeline(t *testing.T) {
	flat := chartMetric([]reportSample{{}}, "Goroutine", "个", 0, func(webSample) float64 { return 3 })
	if flat.Points != "0.00,50.00 300.00,50.00 " || flat.LastY != 50 || flat.Delta != "+0" {
		t.Fatal("单点趋势错误", flat)
	}
	zero := taskReport{start: time.Now(), stride: 1}
	zero.record(zero.start, webSample{GC: 1}, true)
	zero.record(zero.start, webSample{GC: 2}, true)
	if len(zero.samples) != 1 || zero.samples[0].GC != 2 {
		t.Fatal("零耗时调用未合并相同时间点", zero.samples)
	}
	task := taskReport{start: time.Now(), stride: 1}
	for i := 0; i < 10000; i++ {
		task.record(task.start.Add(time.Duration(i)*time.Second), webSample{GC: uint32(i)}, i == 0 || i == 9999)
		if len(task.samples) > sampleLimit {
			t.Fatal("采样超过上限")
		}
	}
	if task.samples[0].GC != 0 || task.samples[len(task.samples)-1].GC != 9999 {
		t.Fatal("丢失首尾样本")
	}
	for i := 1; i < len(task.samples); i++ {
		if task.samples[i].elapsed <= task.samples[i-1].elapsed {
			t.Fatal("时间轴乱序")
		}
	}
	result := callResult{Total: 1000, Stages: []stage{{Name: "parse", Duration: 250}}}
	page := newReportPage(result, task.start, task.start.Add(time.Millisecond), task.samples)
	if page.Stages[0].Share != "25.0%" || page.Tail != "750 µs" || page.Metrics[2].Delta != "+9999" {
		t.Fatal("阶段占比或 GC 增量错误")
	}
	rounded := newReportPage(callResult{Total: 1, Stages: []stage{{Name: "parse", Duration: 2}}}, task.start, task.start.Add(time.Microsecond), task.samples)
	if rounded.Stages[0].Percent != 100 || rounded.Stages[0].Share != "200.0%" {
		t.Fatal("取整后的阶段宽度或占比错误")
	}
}

func TestReportActiveLimit(t *testing.T) {
	s := local(t)
	if err := s.EnableReport("job", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	calls := make([]*Call, maxActiveReports+1)
	for i := range calls {
		calls[i] = s.Begin("job")
		if calls[i] == nil {
			t.Fatal("达到上限前未创建调用", i)
		}
	}
	overflow := calls[maxActiveReports]
	overflow.End(nil)
	if path, err := overflow.Report(); path != "" || err == nil || !strings.Contains(err.Error(), "too many active reports") {
		t.Fatal(path, err)
	}
	for _, call := range calls[:maxActiveReports] {
		call.End(nil)
		if _, err := call.Report(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReportTemplateEscapes(t *testing.T) {
	page := reportPage{
		Point: `<script>alert("point")</script>`,
		Start: `<img src="https://example.invalid/private">`,
		End:   `</title><script>alert("end")</script>`,
		Total: `<b>1s</b>`,
	}
	var body bytes.Buffer
	if err := template.Must(template.New("report").Parse(reportHTML)).Execute(&body, page); err != nil {
		t.Fatal(err)
	}
	html := body.String()
	for _, raw := range []string{`<script>alert`, `<img src=`, `</title><script>`, `<b>1s</b>`} {
		if strings.Contains(html, raw) {
			t.Fatal("模板输出了未转义内容", raw)
		}
	}
	for _, escaped := range []string{"&lt;script&gt;", "&lt;img", "&lt;b&gt;1s&lt;/b&gt;"} {
		if !strings.Contains(html, escaped) {
			t.Fatal("模板缺少转义内容", escaped)
		}
	}
}

func TestReportCloseDuringCall(t *testing.T) {
	s := local(t)
	dir := t.TempDir()
	if err := s.EnableReport("job", dir); err != nil {
		t.Fatal(err)
	}
	c := s.Begin("job")
	deadline := time.Now().Add(3 * time.Second)
	r := s.reports.Load()
	for {
		r.mu.Lock()
		ticks := c.report.ticks
		r.mu.Unlock()
		if ticks > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待周期采样超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i := 0; i <= maxStages; i++ {
		c.Step("write")
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	c.End(nil)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	html := readReport(t, c, dir)
	if !strings.Contains(html, "仅展示前 16 个阶段") || strings.Count(html, "<code>") != maxStages {
		t.Fatal("周期采样或阶段上限异常")
	}
}
