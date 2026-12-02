package app

import (
	"testing"
	"time"

	"auto-checkin/internal/adapter"
)

// 用临时数据目录跑，避免污染真实用户目录。
func withTempDataDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CHECKIN_DATA_DIR", dir)
	// 缓存是包级变量，换目录后要失效，否则会读到上一个测试的文件。
	historyMu.Lock()
	historyCache = nil
	historyMu.Unlock()
}

// TestTrimHistoryKeepsSevenDays 验证每个平台只保留最近 7 天。
func TestTrimHistoryKeepsSevenDays(t *testing.T) {
	withTempDataDir(t)

	// 造 10 天的记录（每天一个成功），日期从旧到新。
	var entries []HistoryEntry
	for i := 9; i >= 0; i-- {
		day := time.Now().AddDate(0, 0, -i)
		entries = append(entries, HistoryEntry{
			Date:    day.Format("2006-01-02"),
			Time:    "09:00",
			Status:  string(adapter.StatusSuccess),
			Points:  10,
			Message: "签到成功",
		})
	}

	got := trimHistory(entries)
	if len(got) != 7 {
		t.Fatalf("期望保留 7 天，实际 %d 天", len(got))
	}
	// 必须是倒序（新的在前）。
	for i := 1; i < len(got); i++ {
		if got[i-1].Date < got[i].Date {
			t.Fatalf("历史未按日期倒序：%v", got)
		}
	}
	// 保留的正好是今天 + 往前 6 天。
	wantOldest := time.Now().AddDate(0, 0, -6).Format("2006-01-02")
	if got[len(got)-1].Date != wantOldest {
		t.Fatalf("最早记录应为 %s，实际 %s", wantOldest, got[len(got)-1].Date)
	}
	wantNewest := time.Now().Format("2006-01-02")
	if got[0].Date != wantNewest {
		t.Fatalf("最新记录应为 %s，实际 %s", wantNewest, got[0].Date)
	}
}

// TestRecordCheckinHistoryDropsOldDays 验证写入时会把 7 天以外的记录丢掉。
func TestRecordCheckinHistoryDropsOldDays(t *testing.T) {
	withTempDataDir(t)

	// 预置 10 天的历史（今天之前 1~10 天）。
	var entries []HistoryEntry
	for i := 1; i <= 10; i++ {
		day := time.Now().AddDate(0, 0, -i)
		entries = append(entries, HistoryEntry{
			Date:   day.Format("2006-01-02"),
			Time:   "09:00",
			Status: string(adapter.StatusSuccess),
		})
	}
	historyMu.Lock()
	historyCache = &HistoryState{Products: map[string][]HistoryEntry{"测试平台": entries}}
	historyMu.Unlock()

	// 再签一次今天。
	RecordCheckinHistory([]adapter.Result{
		{Product: "测试平台", Status: adapter.StatusSuccess, Points: 10},
	})

	got := LoadHistory().Products["测试平台"]
	if len(got) != 7 {
		t.Fatalf("期望保留 7 天，实际 %d 天", len(got))
	}
	for _, e := range got {
		if e.Date == time.Now().AddDate(0, 0, -7).Format("2006-01-02") {
			t.Fatalf("7 天以前的记录没有被丢弃：%v", got)
		}
	}
}

// TestRecordCheckinHistoryMergesSameDay 验证同一天多次签到会合并成一条，
// 积分取当天最大值、状态保留当天最好的一次。
func TestRecordCheckinHistoryMergesSameDay(t *testing.T) {
	withTempDataDir(t)

	// 早上：失败。
	RecordCheckinHistory([]adapter.Result{
		{Product: "测试平台", Status: adapter.StatusError, Message: "网络超时", NeedsAttention: true},
	})
	// 晚上：成功，拿到积分。
	RecordCheckinHistory([]adapter.Result{
		{Product: "测试平台", Status: adapter.StatusSuccess, Points: 50, Streak: 3, Message: "签到成功"},
	})
	// 再手动补做一次：已签到。
	RecordCheckinHistory([]adapter.Result{
		{Product: "测试平台", Status: adapter.StatusAlready, Message: "今日已签到"},
	})

	entries := LoadHistory().Products["测试平台"]
	if len(entries) != 1 {
		t.Fatalf("同一天应合并为 1 条，实际 %d 条", len(entries))
	}
	e := entries[0]
	if e.Status != string(adapter.StatusSuccess) {
		t.Fatalf("状态应保留当天最好的一次(success)，实际 %s", e.Status)
	}
	if e.Points != 50 {
		t.Fatalf("积分应累加，实际 %d", e.Points)
	}
	if e.Streak != 3 {
		t.Fatalf("连签天数应保留，实际 %d", e.Streak)
	}
	if e.NeedsAttention {
		t.Fatal("晚上签到成功后应清除 needsAttention：它表示「需要用户处理」，" +
			"登录恢复正常后继续挂着会让界面一直提示重新登录")
	}
}

// TestStatusRank 验证状态优先级：成功 > 已签到 > 无活动 > 跳过 > 失败。
func TestStatusRank(t *testing.T) {
	cases := []struct {
		s    adapter.Status
		want int
	}{
		{adapter.StatusSuccess, 5},
		{adapter.StatusAlready, 4},
		{adapter.StatusInactive, 3},
		{adapter.StatusSkipped, 2},
		{adapter.StatusError, 1},
	}
	for _, c := range cases {
		if got := statusRank(c.s); got != c.want {
			t.Errorf("statusRank(%s) = %d，期望 %d", c.s, got, c.want)
		}
	}
}

// TestMergeEntryDoesNotDoubleCountPoints 验证同一天多次签到不会让积分翻倍。
//
// 背景：魔搭的 Points 是「今日累计所得」，每次调用都返回 300；早期实现
// 无条件累加，导致历史里出现 600。统一改为取最大值后应恒为 300。
func TestMergeEntryDoesNotDoubleCountPoints(t *testing.T) {
	entries := mergeEntry(nil, adapter.Result{
		Product: "魔搭 ModelScope", Status: adapter.StatusAlready, Points: 300,
	}, "2026-11-23", "18:38")
	entries = mergeEntry(entries, adapter.Result{
		Product: "魔搭 ModelScope", Status: adapter.StatusAlready, Points: 300,
	}, "2026-11-23", "18:41")
	entries = mergeEntry(entries, adapter.Result{
		Product: "魔搭 ModelScope", Status: adapter.StatusAlready, Points: 300,
	}, "2026-11-23", "18:45")

	if len(entries) != 1 {
		t.Fatalf("同一天应合并为 1 条，实际 %d", len(entries))
	}
	if entries[0].Points != 300 {
		t.Fatalf("积分不应累加，期望 300，实际 %d", entries[0].Points)
	}
}

// TestMergeEntryKeepsLargerPoints 验证取最大值：后到的更高积分能覆盖。
func TestMergeEntryKeepsLargerPoints(t *testing.T) {
	entries := mergeEntry(nil, adapter.Result{
		Product: "P", Status: adapter.StatusSuccess, Points: 100,
	}, "2026-11-23", "09:00")
	entries = mergeEntry(entries, adapter.Result{
		Product: "P", Status: adapter.StatusSuccess, Points: 250,
	}, "2026-11-23", "17:00")
	if entries[0].Points != 250 {
		t.Fatalf("应保留较大的积分 250，实际 %d", entries[0].Points)
	}
}

// TestRecordSigninRecordsFillsMissingDay 验证平台明细能补上「应用没记录」的日子。
//
// 真实场景：2026-11-22 用户在 MiniMax 客户端手动签到 +400，但应用当时还没对接，
// 历史里只有一条 skipped。明细回填后应变成 success +400，而不是继续显示「跳过」。
func TestRecordSigninRecordsFillsMissingDay(t *testing.T) {
	withTempDataDir(t)

	// 先造一条当天的 skipped（模拟应用拿不到凭据）。
	RecordCheckinHistory([]adapter.Result{{
		Product: "MiniMax Code", Status: adapter.StatusSkipped,
		Message: "未找到凭据（cookie 文件缺失或桌面端未登录）",
	}})
	today := time.Now().Format("2006-01-02")

	// 明细里当天确实有 +400 的签到。
	RecordSigninRecords("MiniMax Code", []adapter.SigninRecord{
		{Date: today, Time: "00:41", Points: 400},
	})

	h := LoadHistory()
	entries := h.Products["MiniMax Code"]
	if len(entries) != 1 {
		t.Fatalf("同一天应合并为 1 条，实际 %d", len(entries))
	}
	e := entries[0]
	if e.Status != string(adapter.StatusSuccess) {
		t.Fatalf("明细存在即视为成功，实际状态 %q（说明 %q）", e.Status, e.Message)
	}
	if e.Points != 400 {
		t.Fatalf("积分应为 400，实际 %d", e.Points)
	}
	if e.Time != "00:41" {
		t.Fatalf("时间应取明细的到账时间 00:41，实际 %q", e.Time)
	}
	if e.NeedsAttention {
		t.Fatal("已签到不应再标 needsAttention")
	}
}

// TestRecordSigninRecordsKeepsHigherPoints 验证回填不会把已有更高的积分改小。
func TestRecordSigninRecordsKeepsHigherPoints(t *testing.T) {
	withTempDataDir(t)
	today := time.Now().Format("2006-01-02")

	RecordCheckinHistory([]adapter.Result{{
		Product: "P", Status: adapter.StatusSuccess, Points: 900, Message: "签到成功 +900 积分",
	}})
	RecordSigninRecords("P", []adapter.SigninRecord{{Date: today, Time: "09:00", Points: 400}})

	entries := LoadHistory().Products["P"]
	if entries[0].Points != 900 {
		t.Fatalf("不应改小已有积分，期望 900，实际 %d", entries[0].Points)
	}
	if entries[0].Message != "签到成功 +900 积分" {
		t.Fatalf("同状态应保留更完整文案，实际 %q", entries[0].Message)
	}
}

// TestRecordSigninRecordsOnlySevenDays 验证明细回填同样受 7 天窗口约束。
func TestRecordSigninRecordsOnlySevenDays(t *testing.T) {
	withTempDataDir(t)
	var recs []adapter.SigninRecord
	for i := 0; i < 12; i++ {
		recs = append(recs, adapter.SigninRecord{
			Date:   time.Now().AddDate(0, 0, -i).Format("2006-01-02"),
			Time:   "09:00",
			Points: 400,
		})
	}
	RecordSigninRecords("P", recs)
	if got := len(LoadHistory().Products["P"]); got != 7 {
		t.Fatalf("应只保留 7 天，实际 %d", got)
	}
}

// TestRecordSigninRecordsIgnoresEmpty 验证空入参不会写出空平台。
func TestRecordSigninRecordsIgnoresEmpty(t *testing.T) {
	withTempDataDir(t)
	RecordSigninRecords("", []adapter.SigninRecord{{Date: "2026-11-24", Points: 400}})
	RecordSigninRecords("P", nil)
	if got := len(LoadHistory().Products); got != 0 {
		t.Fatalf("空入参不应写入任何平台，实际 %d 个", got)
	}
}

// TestMergeEntryClearsAttentionWhenResolved 验证问题解决后告警标记会被清掉。
//
// 真实场景：小浣熊未登录时签到返回 error + needsAttention，
// 用户在应用里重新登录后签到成功，界面上不该再挂着「需要重新登录」。
func TestMergeEntryClearsAttentionWhenResolved(t *testing.T) {
	entries := mergeEntry(nil, adapter.Result{
		Product: "商汤小浣熊", Status: adapter.StatusError,
		Message: "登录态已失效，请重新登录", NeedsAttention: true,
	}, "2026-11-24", "01:11")
	if !entries[0].NeedsAttention {
		t.Fatal("失败记录应带 needsAttention")
	}

	// 重新登录后当天签到成功。
	entries = mergeEntry(entries, adapter.Result{
		Product: "商汤小浣熊", Status: adapter.StatusAlready, Points: 300,
		Message: "今日额度已到账 +300",
	}, "2026-11-24", "01:24")

	if len(entries) != 1 {
		t.Fatalf("同一天应合并为 1 条，实际 %d", len(entries))
	}
	if entries[0].NeedsAttention {
		t.Fatal("状态变好后应清除 needsAttention，否则界面一直提示重新登录")
	}
	if entries[0].Status != string(adapter.StatusAlready) {
		t.Fatalf("状态应更新为 already，实际 %q", entries[0].Status)
	}
}

// TestMergeEntryKeepsAttentionOnNewFailure 验证同状态失败仍会置位告警。
func TestMergeEntryKeepsAttentionOnNewFailure(t *testing.T) {
	entries := mergeEntry(nil, adapter.Result{
		Product: "P", Status: adapter.StatusError, Message: "失败1",
	}, "2026-11-24", "09:00")
	// 同状态再次失败且带告警：应保持置位。
	entries = mergeEntry(entries, adapter.Result{
		Product: "P", Status: adapter.StatusError, Message: "失败2", NeedsAttention: true,
	}, "2026-11-24", "10:00")
	if !entries[0].NeedsAttention {
		t.Fatal("同状态失败应保持 needsAttention")
	}
}
