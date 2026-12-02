package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"auto-checkin/internal/adapter"
)

// writeTestLog 在临时目录写一份模拟日志，返回路径。
func writeTestLog(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "checkin.log")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatalf("写测试日志失败: %v", err)
	}
	return p
}

// TestBackfillHistoryFromLog 验证日志回填：老格式（无 time 字段）的行
// 按前置时间锚点归到正确日期，并按天合并。
func TestBackfillHistoryFromLog(t *testing.T) {
	withTempDataDir(t)

	day1 := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	day2 := time.Now().Format("2006-01-02")

	// 第一轮（昨天）：结果行没有 time，靠后面的 Note 行定位。
	// 第二轮（今天）：同样没有 time。
	log := `{"product":"平台A","status":"success","points":100,"message":"签到成功"}
{"product":"平台B","status":"already","message":"今日已签到"}
[` + day1 + ` 09:00:07] 成长中心：今日无可领取
{"product":"平台A","status":"already","message":"今日已签到"}
{"product":"平台B","status":"error","message":"网络超时","needs_attention":true}
[` + day2 + ` 09:00:07] 成长中心：今日无可领取
`
	p := writeTestLog(t, log)
	res, err := BackfillHistoryFromLog(p)
	if err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	if res.Entries != 4 {
		t.Fatalf("期望解析 4 条记录，实际 %d", res.Entries)
	}
	if res.Products != 2 {
		t.Fatalf("期望涉及 2 个平台，实际 %d", res.Products)
	}

	h := LoadHistory()

	// 平台A：昨天 success(+100)，今天 already。
	a := h.Products["平台A"]
	if len(a) != 2 {
		t.Fatalf("平台A 期望 2 天记录，实际 %d：%v", len(a), a)
	}
	if a[0].Date != day2 || a[0].Status != string(adapter.StatusAlready) {
		t.Fatalf("平台A 最新一条应为今天 already，实际 %+v", a[0])
	}
	if a[1].Date != day1 || a[1].Status != string(adapter.StatusSuccess) || a[1].Points != 100 {
		t.Fatalf("平台A 昨天记录不正确：%+v", a[1])
	}

	// 平台B：昨天 already，今天 error（需要关注）。
	b := h.Products["平台B"]
	if len(b) != 2 {
		t.Fatalf("平台B 期望 2 天记录，实际 %d：%v", len(b), b)
	}
	if b[0].Status != string(adapter.StatusError) || !b[0].NeedsAttention {
		t.Fatalf("平台B 今天应为 error 且 needsAttention：%+v", b[0])
	}
}

// TestBackfillHistoryFromLogIsIdempotent 验证重复回填不会让积分翻倍。
func TestBackfillHistoryFromLogIsIdempotent(t *testing.T) {
	withTempDataDir(t)

	today := time.Now().Format("2006-01-02")
	log := `{"product":"平台A","status":"success","points":100,"message":"签到成功"}
[` + today + ` 09:00:07] 成长中心：今日无可领取
`
	p := writeTestLog(t, log)

	for i := 0; i < 3; i++ {
		if _, err := BackfillHistoryFromLog(p); err != nil {
			t.Fatalf("第 %d 次回填失败: %v", i+1, err)
		}
	}

	a := LoadHistory().Products["平台A"]
	if len(a) != 1 {
		t.Fatalf("同一天应只有 1 条，实际 %d", len(a))
	}
	if a[0].Points != 100 {
		t.Fatalf("重复回填不应叠加积分，期望 100，实际 %d", a[0].Points)
	}
}

// TestBackfillHistorySkipsOldDays 验证 7 天窗口外的记录不会回填。
func TestBackfillHistorySkipsOldDays(t *testing.T) {
	withTempDataDir(t)

	oldDay := time.Now().AddDate(0, 0, -30).Format("2006-01-02")
	log := `{"product":"平台A","status":"success","points":100}
[` + oldDay + ` 09:00:07] 成长中心：旧记录
`
	p := writeTestLog(t, log)
	res, err := BackfillHistoryFromLog(p)
	if err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	if res.Entries != 0 {
		t.Fatalf("7 天以前的记录不应回填，实际解析 %d 条", res.Entries)
	}
	if len(LoadHistory().Products["平台A"]) != 0 {
		t.Fatalf("不应写入任何历史")
	}
}

// TestParseLogNoteTime 验证 Note 行时间解析。
func TestParseLogNoteTime(t *testing.T) {
	d, hm, ok := parseLogNoteTime("[2026-11-21 09:00:07] 成长中心：测试")
	if !ok || d != "2026-11-21" || hm != "09:00" {
		t.Fatalf("解析结果不正确: %q %q %v", d, hm, ok)
	}
	if _, _, ok := parseLogNoteTime("不是时间行"); ok {
		t.Fatalf("非 Note 行不应解析成功")
	}
}
