package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/datadir"
)

// historyDays 是界面上每个平台保留的签到天数。
// 更早的记录不会丢——完整历史一直写在 checkin.log 里（每条一行 JSON，
// 自带时间戳），这里只是界面上不再展示。
const historyDays = 7

// HistoryEntry 是某个平台某一天的签到记录。
// 同一天可能跑多次（早上定时 + 晚上定时 + 手动补做），它们会合并成一条：
// 积分累加，状态取当天最好的一次。
type HistoryEntry struct {
	Date           string `json:"date"`                     // 2006-01-02
	Time           string `json:"time"`                     // 09:04
	Status         string `json:"status"`                   // success / already / skipped / error ...
	Points         int    `json:"points,omitempty"`         // 当天累计获得积分
	Streak         int    `json:"streak,omitempty"`         // 连签天数
	Message        string `json:"message,omitempty"`        // 结果说明
	NeedsAttention bool   `json:"needsAttention,omitempty"` // 登录态失效等，需要用户处理
}

// HistoryState 是按平台索引的签到历史缓存。
type HistoryState struct {
	Products  map[string][]HistoryEntry `json:"products"`
	UpdatedAt string                    `json:"updatedAt,omitempty"`
}

var (
	historyMu    sync.RWMutex
	historyCache *HistoryState
)

// historyStatePath 是签到历史缓存文件。
func historyStatePath() string { return datadir.Path("checkin_history.json") }

// LoadHistory 读取签到历史缓存（没有则返回空缓存）。
func LoadHistory() *HistoryState {
	historyMu.RLock()
	if historyCache != nil {
		out := copyHistory(historyCache)
		historyMu.RUnlock()
		return out
	}
	historyMu.RUnlock()

	data, err := os.ReadFile(historyStatePath())
	if err != nil {
		return &HistoryState{Products: map[string][]HistoryEntry{}}
	}
	var s HistoryState
	if err := json.Unmarshal(data, &s); err != nil || s.Products == nil {
		return &HistoryState{Products: map[string][]HistoryEntry{}}
	}
	historyMu.Lock()
	historyCache = &s
	historyMu.Unlock()
	return copyHistory(&s)
}

// copyHistory 复制一份历史，避免调用方改到缓存本体。
func copyHistory(s *HistoryState) *HistoryState {
	out := &HistoryState{Products: map[string][]HistoryEntry{}, UpdatedAt: s.UpdatedAt}
	for k, v := range s.Products {
		out.Products[k] = append([]HistoryEntry(nil), v...)
	}
	return out
}

// loadHistoryLocked 读取历史缓存；调用方必须持有 historyMu。
func loadHistoryLocked() *HistoryState {
	if historyCache != nil {
		return historyCache
	}
	data, err := os.ReadFile(historyStatePath())
	if err != nil {
		historyCache = &HistoryState{Products: map[string][]HistoryEntry{}}
		return historyCache
	}
	var s HistoryState
	if err := json.Unmarshal(data, &s); err != nil || s.Products == nil {
		historyCache = &HistoryState{Products: map[string][]HistoryEntry{}}
		return historyCache
	}
	historyCache = &s
	return historyCache
}

// saveHistoryLocked 写回缓存文件与内存；调用方必须持有 historyMu。
func saveHistoryLocked(state *HistoryState) {
	if state.Products == nil {
		state.Products = map[string][]HistoryEntry{}
	}
	// 每个平台统一裁剪到最近 7 天并按日期倒序。
	for k, v := range state.Products {
		state.Products[k] = trimHistory(v)
	}
	state.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	data, err := json.MarshalIndent(state, "", "  ")
	if err == nil {
		_ = os.WriteFile(historyStatePath(), data, 0600)
	}
	historyCache = copyHistory(state)
}

// RecordCheckinHistory 把一轮签到结果写进历史缓存。
//
// 每轮签到（定时 / 启动自动 / 手动补做）都会调用它，因此界面上的历史
// 覆盖所有入口，不只是用户手动点的那次。
func RecordCheckinHistory(results []adapter.Result) {
	if len(results) == 0 {
		return
	}
	now := time.Now()
	today := now.Format("2006-01-02")
	hhmm := now.Format("15:04")

	historyMu.Lock()
	defer historyMu.Unlock()

	state := loadHistoryLocked()
	if state.Products == nil {
		state.Products = map[string][]HistoryEntry{}
	}
	for _, r := range results {
		if r.Product == "" {
			continue
		}
		state.Products[r.Product] = mergeEntry(state.Products[r.Product], r, today, hhmm)
	}
	saveHistoryLocked(state)
}

// RecordSigninRecords 用平台积分明细里的签到事实补齐历史。
//
// 与 RecordCheckinHistory 的分工：
//   - RecordCheckinHistory 记的是「本轮检查的结果」，应用没跑过就没有记录；
//   - 这里的数据来自平台的积分明细，是平台侧的权威事实，因此能补上
//     应用当时没运行、或还没对接时用户自己在客户端签到的那些天。
//
// 状态标 success（明细存在即代表那天确实发放过），积分取最大值，
// 所以不会把已有更高的记录改小；已有更完整的说明文案也不会被覆盖。
func RecordSigninRecords(product string, records []adapter.SigninRecord) {
	if product == "" || len(records) == 0 {
		return
	}

	historyMu.Lock()
	defer historyMu.Unlock()

	state := loadHistoryLocked()
	if state.Products == nil {
		state.Products = map[string][]HistoryEntry{}
	}
	entries := state.Products[product]
	for _, r := range records {
		entries = mergeEntry(entries, adapter.Result{
			Product: product,
			Status:  adapter.StatusSuccess,
			Points:  r.Points,
			Message: fmt.Sprintf("平台明细 +%d 积分", r.Points),
		}, r.Date, r.Time)
	}
	state.Products[product] = trimHistory(entries)
	saveHistoryLocked(state)
}

// mergeEntry 把一条签到结果并入某个平台的历史。
//
// 同一天已有记录时合并到那一条上（一天只保留一条）：积分取当天最大值、
// 状态保留当天最好的一次、连签天数取最大、needsAttention 取或；同日且
// 状态相同时取信息更全的说明。日期不同则新增。
//
// 实时签到、日志回填、平台明细回填三条路径共用这套规则，保证产出一致。
func mergeEntry(entries []HistoryEntry, r adapter.Result, date, hhmm string) []HistoryEntry {
	for i := range entries {
		if entries[i].Date != date {
			continue
		}
		// 积分取当天最大值，不做累加。
		//
		// 各平台 Points 语义并不统一：MiniMax 返回「本次获得」（第二次签到时为 0），
		// 魔搭返回「今日累计所得」（每次都返回 300）。累加会让后者翻倍（300→600），
		// 取最大值对两种口径都正确：前者 0 不影响、后者不会被重复计入。
		if r.Points > entries[i].Points {
			entries[i].Points = r.Points
		}
		if r.Streak > entries[i].Streak {
			entries[i].Streak = r.Streak
		}
		if statusRank(r.Status) > statusRank(adapter.Status(entries[i].Status)) {
			entries[i].Status = string(r.Status)
			entries[i].Message = r.Message
			entries[i].Time = hhmm
			entries[i].Streak = r.Streak
			// 状态变好说明之前的问题已经解决（典型场景：重新登录后签到成功），
			// 告警标记要跟着清掉，否则「需要重新登录」会一直挂在界面上。
			entries[i].NeedsAttention = r.NeedsAttention
		} else {
			if r.NeedsAttention {
				entries[i].NeedsAttention = true
			}
			if r.Status == adapter.Status(entries[i].Status) && len(r.Message) > len(entries[i].Message) {
				// 状态相同时取信息更全的描述：同一天重跑后消息可能更详细
				// （例如适配器升级后文案补上了连签天数/今日积分），
				// 沿用旧的会一直显示残缺文案。时间不动，保留首次达成该状态的时刻。
				entries[i].Message = r.Message
			}
		}
		return entries
	}
	return append(entries, HistoryEntry{
		Date:           date,
		Time:           hhmm,
		Status:         string(r.Status),
		Points:         r.Points,
		Streak:         r.Streak,
		Message:        r.Message,
		NeedsAttention: r.NeedsAttention,
	})
}

// trimHistory 只保留最近 historyDays 天，且按日期倒序（新的在前）。
func trimHistory(entries []HistoryEntry) []HistoryEntry {
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Date > entries[j].Date
	})
	if len(entries) > historyDays {
		entries = entries[:historyDays]
	}
	return entries
}

// statusRank 给签到状态排序：数值越大越好。
// 同一天多次签到时保留最好的那次状态（成功 > 已签到 > 无活动 > 跳过 > 失败）。
func statusRank(s adapter.Status) int {
	switch s {
	case adapter.StatusSuccess:
		return 5
	case adapter.StatusAlready:
		return 4
	case adapter.StatusInactive:
		return 3
	case adapter.StatusSkipped:
		return 2
	case adapter.StatusError:
		return 1
	default:
		return 0
	}
}

// BackfillResult 描述一次日志回填的结果，供命令行输出。
type BackfillResult struct {
	// Entries 是从日志里解析并写入的历史条目数。
	Entries int `json:"entries"`
	// Products 是涉及到的平台数。
	Products int `json:"products"`
	// Days 是保留下来的有效日期列表（倒序）。
	Days []string `json:"days"`
}

// logEntry 是日志里的一行签到结果。
// 老版本的日志没有 time 字段（那是 2026-11-23 才加上的），需要按上下文推断。
type logEntry struct {
	Product        string `json:"product"`
	Status         string `json:"status"`
	Points         int    `json:"points"`
	Streak         int    `json:"streak"`
	Message        string `json:"message"`
	NeedsAttention bool   `json:"needs_attention"`
	Time           string `json:"time"`
}

// BackfillHistoryFromLog 把日志文件里最近 historyDays 天的签到记录回填到界面缓存。
//
// 用于两个场景：新装/换机后想立刻看到历史，以及界面缓存被清掉后的恢复。
//
// 老日志行没有 time 字段，这里按上下文推断。日志的书写顺序是「本轮结果行
// → 该轮成长中心的 Note 行」（见 RunCheckin），所以结果行应当由**它后面
// 最近的一条带时间行**来定位；只有日志末尾被截断、后面找不到锚点时，才
// 退回用前面最近的锚点。
//
// 回填是幂等的：同一天同一平台直接按日志重新聚合后覆盖，而不是叠加到
// 已有值上，重复执行不会让积分翻倍。
func BackfillHistoryFromLog(logPath string) (BackfillResult, error) {
	var res BackfillResult
	data, err := os.ReadFile(logPath)
	if err != nil {
		return res, err
	}

	// 先把日志解析成带类型与时间的行序列。
	type timeMark struct{ date, hhmm string }
	type logLine struct {
		isResult bool
		mark     timeMark // 该行自身携带的时间（Note 行或新格式结果行）
		entry    logEntry
	}

	var lines []logLine
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		// Note 行：[2026-11-21 09:00:07] 成长中心：…
		if strings.HasPrefix(line, "[") {
			if d, h, ok := parseLogNoteTime(line); ok {
				lines = append(lines, logLine{mark: timeMark{d, h}})
			}
			continue
		}
		var e logEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Product == "" {
			continue
		}
		ll := logLine{isResult: true, entry: e}
		// 新格式自带时间戳，优先用它。
		if e.Time != "" {
			if t, perr := time.ParseInLocation("2006-01-02 15:04:05", e.Time, time.Local); perr == nil {
				ll.mark = timeMark{t.Format("2006-01-02"), t.Format("15:04")}
			}
		}
		lines = append(lines, ll)
	}
	if err := sc.Err(); err != nil {
		return res, err
	}

	// 预先算好每个位置「向后最近」与「向前最近」的时间锚点。
	next := make([]timeMark, len(lines))
	var cur timeMark
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].mark.date != "" {
			cur = lines[i].mark
		}
		next[i] = cur
	}
	prev := make([]timeMark, len(lines))
	cur = timeMark{}
	for i := 0; i < len(lines); i++ {
		if lines[i].mark.date != "" {
			cur = lines[i].mark
		}
		prev[i] = cur
	}

	now := time.Now()
	today := now.Format("2006-01-02")
	cutoff := now.AddDate(0, 0, -(historyDays - 1)).Format("2006-01-02")

	agg := map[string][]HistoryEntry{}
	for i, l := range lines {
		if !l.isResult {
			continue
		}
		m := l.mark
		if m.date == "" {
			// 优先用后面的锚点（结果行属于紧随其后的那轮 Note）。
			if next[i].date != "" {
				m = next[i]
			} else {
				m = prev[i]
			}
		}
		if m.date == "" || m.date < cutoff || m.date > today {
			continue
		}
		r := adapter.Result{
			Product:        l.entry.Product,
			Status:         adapter.Status(l.entry.Status),
			Points:         l.entry.Points,
			Streak:         l.entry.Streak,
			Message:        l.entry.Message,
			NeedsAttention: l.entry.NeedsAttention,
		}
		agg[l.entry.Product] = mergeEntry(agg[l.entry.Product], r, m.date, m.hhmm)
	}

	historyMu.Lock()
	defer historyMu.Unlock()

	state := loadHistoryLocked()
	daySet := map[string]bool{}
	for prod, logEntries := range agg {
		if len(logEntries) == 0 {
			continue
		}
		// 以日期为键合并：日志是权威来源，同日已有条目按积分取大值后再覆盖，
		// 避免「实时记录已经算过一次积分，回填又叠一遍」。
		byDate := map[string]HistoryEntry{}
		for _, e := range state.Products[prod] {
			byDate[e.Date] = e
		}
		for _, e := range logEntries {
			if old, ok := byDate[e.Date]; ok && old.Points > e.Points {
				e.Points = old.Points
			}
			byDate[e.Date] = e
			daySet[e.Date] = true
		}
		merged := make([]HistoryEntry, 0, len(byDate))
		for _, e := range byDate {
			merged = append(merged, e)
		}
		state.Products[prod] = trimHistory(merged)
		res.Entries += len(logEntries)
		res.Products++
	}
	saveHistoryLocked(state)

	for d := range daySet {
		res.Days = append(res.Days, d)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(res.Days)))
	return res, nil
}

// parseLogNoteTime 从 "[2006-01-02 15:04:05] …" 形式的日志行里取出日期与时间。
func parseLogNoteTime(line string) (date, hhmm string, ok bool) {
	if len(line) < 21 || line[0] != '[' || line[20] != ']' {
		return "", "", false
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", line[1:20], time.Local)
	if err != nil {
		return "", "", false
	}
	return t.Format("2006-01-02"), t.Format("15:04"), true
}
