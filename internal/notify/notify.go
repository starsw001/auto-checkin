package notify

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"auto-checkin/internal/adapter"
)

// Logger writes one JSON line per check-in result.
type Logger struct {
	mu   sync.Mutex
	path string
	file *os.File
}

// New opens (append/create) the log file.
func New(path string) (*Logger, error) {
	if path == "" {
		path = "checkin.log"
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}
	return &Logger{path: path, file: f}, nil
}

// logRecord 是日志里的一行：在签到结果之外补上本地时间戳。
//
// 日志是**全量**历史（界面只展示最近 7 天），没有时间戳就没法按天回看
// 哪条记录属于哪一天。保持一行一条 JSON，方便后续用脚本解析。
type logRecord struct {
	adapter.Result
	Time string `json:"time"`
}

// Record writes a single result as a JSON line.
func (l *Logger) Record(r adapter.Result) {
	b, _ := json.Marshal(logRecord{Result: r, Time: time.Now().Format("2006-01-02 15:04:05")})
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintln(l.file, string(b))
}

// Note writes a plain-text note to the log (diagnostics, startup state…).
func (l *Logger) Note(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.file, "[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}

// Close flushes and closes the log file.
func (l *Logger) Close() error { return l.file.Close() }

// Summary returns a human-readable one-line rollup (mirrors the reference report).
func Summary(results []adapter.Result) string {
	var ok, skip, err int
	for _, r := range results {
		switch r.Status {
		case adapter.StatusError:
			err++
		case adapter.StatusSkipped:
			skip++
		default:
			ok++
		}
	}
	return fmt.Sprintf("签到完成：成功 %d，跳过 %d，失败 %d", ok, skip, err)
}
