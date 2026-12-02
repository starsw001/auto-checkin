package adapter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// minimaxStatusFixture 是签到状态接口的真实返回（2026-11 实测，已脱敏）。
// 关键点：成功码在 base_resp.status_code，且没有 total_credits 字段。
const minimaxStatusFixture = `{
  "base_resp": { "status_code": 0, "status_msg": "ok" },
  "data": {
    "days": [
      { "bonus_points": 0, "day_no": 1, "is_today": false, "points": 400, "status": 3 },
      { "bonus_points": 0, "day_no": 2, "is_today": true,  "points": 400, "status": 3 },
      { "bonus_points": 0, "day_no": 3, "is_today": false, "points": 400, "status": 1 },
      { "bonus_points": 0, "day_no": 4, "is_today": false, "points": 1000, "status": 1 }
    ],
    "scene": 2
  }
}`

// TestRespOKSupportsBaseResp 验证 respOK 认 base_resp.status_code。
// 这是本次修复的核心：旧实现只认顶层 code，导致 MiniMax 的成功响应被判失败，
// 且 claim 失败也会因为 code==0 的默认值被误判成成功。
func TestRespOKSupportsBaseResp(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(minimaxStatusFixture), &m); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	if !respOK(m) {
		t.Fatal("base_resp.status_code=0 应判定为成功")
	}

	// 失败场景
	var bad map[string]any
	_ = json.Unmarshal([]byte(`{"base_resp":{"status_code":10001,"status_msg":"already signed"}}`), &bad)
	if respOK(bad) {
		t.Fatal("base_resp.status_code=10001 不应判定为成功")
	}
	if got := baseStatusCode(bad); got != 10001 {
		t.Fatalf("baseStatusCode 应为 10001，实际 %d", got)
	}
	if got := baseStatusMsg(bad); got != "already signed" {
		t.Fatalf("baseStatusMsg 应为 already signed，实际 %q", got)
	}
}

// TestParseMinimaxPanelToday 验证签到面板解析：今日格子与连签天数。
func TestParseMinimaxPanelToday(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(minimaxStatusFixture), &raw); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	data := asMap(raw["data"])
	p := parseMinimaxPanel(data)

	if len(p.Days) != 4 {
		t.Fatalf("应解析出 4 天，实际 %d", len(p.Days))
	}
	today := p.today()
	if !today.IsToday {
		t.Fatal("应找到 is_today 的格子")
	}
	if today.DayNo != 2 || today.Points != 400 || today.Status != 3 {
		t.Fatalf("今日格子不正确：%+v", today)
	}
	// status==3 的有第 1、2 天，共 2 天。
	if got := p.signedDays(); got != 2 {
		t.Fatalf("连签天数应为 2，实际 %d", got)
	}
}

// TestParseMinimaxPanelEmpty 验证异常数据不会 panic。
func TestParseMinimaxPanelEmpty(t *testing.T) {
	p := parseMinimaxPanel(nil)
	if len(p.Days) != 0 || p.signedDays() != 0 {
		t.Fatalf("空数据应返回零值，实际 %+v", p)
	}
	if d := p.today(); d.DayNo != 0 {
		t.Fatalf("空数据 today 应为零值，实际 %+v", d)
	}
}

// TestMiniMaxAuthErrCodes 验证登录态失效码判定。
func TestMiniMaxAuthErrCodes(t *testing.T) {
	for _, code := range []int{401, 403, 10002, 42001} {
		if !isMiniMaxAuthErr(code) {
			t.Errorf("code=%d 应判定为登录态失效", code)
		}
	}
	for _, code := range []int{0, 10001, 40001, 500} {
		if isMiniMaxAuthErr(code) {
			t.Errorf("code=%d 不应判定为登录态失效", code)
		}
	}
}

// TestSumMiniMaxCredits 验证余额与今日所得的计算：
// 过期明细不计入余额，今日所得只算当天发放的。
func TestSumMiniMaxCredits(t *testing.T) {
	now := time.Date(2026, 11, 23, 18, 0, 0, 0, time.Local)
	dayStart := time.Date(2026, 11, 23, 0, 0, 0, 0, time.Local).UnixMilli()

	details := []minimaxCreditDetail{
		// 今天发放的 400，未过期
		{GrantedAmount: "400.00", RemainingAmount: "400.00", GrantedAtMs: dayStart + 3600_000, ExpireAtMs: now.AddDate(0, 1, 0).UnixMilli()},
		// 昨天发放的 400，未过期
		{GrantedAmount: "400.00", RemainingAmount: "400.00", GrantedAtMs: dayStart - 3600_000, ExpireAtMs: now.AddDate(0, 1, 0).UnixMilli()},
		// 已过期，不应计入余额
		{GrantedAmount: "1000.00", RemainingAmount: "1000.00", GrantedAtMs: dayStart - 86400_000, ExpireAtMs: now.AddDate(0, 0, -1).UnixMilli()},
	}
	total, today := sumMiniMaxCredits(details, now)
	if total != 800 {
		t.Fatalf("余额应为 800（排除过期），实际 %v", total)
	}
	if today != 400 {
		t.Fatalf("今日所得应为 400，实际 %v", today)
	}
}

// TestFormatCreditAmount 验证积分展示格式。
func TestFormatCreditAmount(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{800, "800"},
		{1196.27, "1196.27"},
		{0, ""},
	}
	for _, c := range cases {
		if got := formatCreditAmount(c.in); got != c.want {
			t.Errorf("formatCreditAmount(%v) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestParseMiniMaxCredits 验证明细解析（金额是字符串，不是数字）。
func TestParseMiniMaxCredits(t *testing.T) {
	var raw map[string]any
	payload := `{"base_resp":{"status_code":0},"details":[{"consumed_amount":"0.00","credit_type":2,"expire_at_ms":1797955200000,"granted_amount":"400.00","granted_at_ms":1795402711290,"remaining_amount":"400.00"}],"total_count":1}`
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	list := parseMiniMaxCredits(raw["details"])
	if len(list) != 1 {
		t.Fatalf("应解析 1 条，实际 %d", len(list))
	}
	d := list[0]
	if d.RemainingAmount != "400.00" || d.GrantedAmount != "400.00" {
		t.Fatalf("金额字段解析不正确：%+v", d)
	}
	if d.ExpireAtMs != 1797955200000 || d.GrantedAtMs != 1795402711290 {
		t.Fatalf("时间戳解析不正确：%+v", d)
	}
	if d.CreditType != 2 {
		t.Fatalf("credit_type 解析不正确：%+v", d)
	}
}

// TestMiniMaxWrapErrUnauthorized 验证 token 失效时给出可执行的指引，
// 而不是让下游显示「签到失败 code=0」。
func TestMiniMaxWrapErrUnauthorized(t *testing.T) {
	a := NewMiniMaxAdapter()
	r := a.wrapErr(errMiniMaxUnauthorized)
	if r.Status != StatusError {
		t.Fatalf("应为 error 状态，实际 %s", r.Status)
	}
	if !r.NeedsAttention {
		t.Fatal("token 失效应标记 needsAttention")
	}
	if !strings.Contains(r.Message, "客户端") {
		t.Fatalf("提示应指引用户打开客户端，实际 %q", r.Message)
	}
}

// TestMiniMaxCheckinExpiredToken 验证 token 已过期时直接返回明确错误，
// 不再发请求、也不会误报 code=0。
func TestMiniMaxCheckinExpiredToken(t *testing.T) {
	a := NewMiniMaxAdapter()
	// expires_ms 设为 1（1970 年），必然已过期。
	auth := Auth{
		Token: "mmoat_fake",
		Extra: map[string]string{
			"minimax_uid":        "123",
			"minimax_expires_ms": "1",
		},
	}
	r, err := a.Checkin(context.Background(), auth)
	if err != nil {
		t.Fatalf("不应返回 error 对象: %v", err)
	}
	if r.Status != StatusError || !r.NeedsAttention {
		t.Fatalf("应为 error + needsAttention，实际 %s / %v", r.Status, r.NeedsAttention)
	}
	if !strings.Contains(r.Message, "过期") {
		t.Fatalf("提示应说明已过期，实际 %q", r.Message)
	}
}

// TestMiniMaxCheckinNoToken 验证无 token 时返回 skipped 而非报错。
func TestMiniMaxCheckinNoToken(t *testing.T) {
	a := NewMiniMaxAdapter()
	r, err := a.Checkin(context.Background(), Auth{})
	if err != nil {
		t.Fatalf("不应返回 error: %v", err)
	}
	if r.Status != StatusSkipped {
		t.Fatalf("无凭据应为 skipped，实际 %s", r.Status)
	}
}

// TestNextReward 验证「下一档奖励」的定位。
//
// 本轮奖励并不均等：第 1-3 天 400、第 4 天 1,000。
// 今天（第 2 天）已签，下一档应是第 3 天的 400；
// 今天（第 3 天）已签，下一档应是第 4 天的 1,000。
func TestNextReward(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(minimaxStatusFixture), &raw); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	p := parseMinimaxPanel(asMap(raw["data"]))

	if nd, np := p.nextReward(2); nd != 3 || np != 400 {
		t.Fatalf("第 2 天已签时下一档应为 (3, 400)，实际 (%d, %d)", nd, np)
	}
	if nd, np := p.nextReward(3); nd != 4 || np != 1000 {
		t.Fatalf("第 3 天已签时下一档应为 (4, 1000)，实际 (%d, %d)", nd, np)
	}
	// 本轮最后一个格子之后没有更晚的未签格子。
	if nd, np := p.nextReward(4); nd != 0 || np != 0 {
		t.Fatalf("第 4 天之后应无下一档，实际 (%d, %d)", nd, np)
	}
	// 已领取的格子不算「下一档」：把第 3 天标成已签，应跳到第 4 天。
	p.Days[2].Status = 3
	if nd, np := p.nextReward(2); nd != 4 || np != 1000 {
		t.Fatalf("跳过已签格子后应为 (4, 1000)，实际 (%d, %d)", nd, np)
	}
}

// TestMiniMaxGrantMessage 验证成功文案的组装。
func TestMiniMaxGrantMessage(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(minimaxStatusFixture), &raw); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	p := parseMinimaxPanel(asMap(raw["data"]))

	got := minimaxGrantMessage(p, 3, 400)
	want := "签到成功，第 3 天 +400 积分；第 4 天 +1000"
	if got != want {
		t.Fatalf("文案应为 %q，实际 %q", want, got)
	}

	// 本轮签满时没有「下一档」，文案不带尾巴。
	if got := minimaxGrantMessage(p, 4, 1000); got != "签到成功，第 4 天 +1000 积分" {
		t.Fatalf("签满后文案应为单句，实际 %q", got)
	}
}

// TestSumMiniMaxSignins 验证从积分明细里挑出签到记录。
//
// 真实明细（2026-11-24 实测）只有 credit_type=2 的签到条目，金额是字符串。
// 非签到类型（如将来的任务奖励、兑换）必须排除，否则会把别的来源算成签到。
func TestSumMiniMaxSignins(t *testing.T) {
	// 2026-11-22 21:46:04、11-23 10:58:31、11-24 00:41:33（本地时区）
	mk := func(ms int64) int64 { return ms }
	_ = mk
	details := []minimaxCreditDetail{
		{CreditType: 2, GrantedAmount: "400.00", GrantedAtMs: 1795452093936}, // 11-24 00:41:33
		{CreditType: 2, GrantedAmount: "400.00", GrantedAtMs: 1795364311000}, // 11-23 10:58:31
		{CreditType: 2, GrantedAmount: "400.00", GrantedAtMs: 1795277764000}, // 11-22 21:46:04
		{CreditType: 9, GrantedAmount: "800.00", GrantedAtMs: 1795364311000}, // 非签到，应排除
		{CreditType: 2, GrantedAmount: "0.00", GrantedAtMs: 0},               // 无到账时间，应排除
	}
	got := sumMiniMaxSignins(details)
	if len(got) != 3 {
		t.Fatalf("应得到 3 条签到记录，实际 %d：%+v", len(got), got)
	}
	// 倒序：最新的在前。
	if got[0].Date <= got[1].Date || got[1].Date <= got[2].Date {
		t.Fatalf("应按日期倒序，实际 %+v", got)
	}
	for _, r := range got {
		if r.Points != 400 {
			t.Fatalf("积分应为 400，实际 %d（%s）", r.Points, r.Date)
		}
	}
}

// TestSumMiniMaxSigninsMergesSameDay 验证同一天多条签到明细会合并，
// 时间取最早的一次（到账时间以首次为准）。
func TestSumMiniMaxSigninsMergesSameDay(t *testing.T) {
	details := []minimaxCreditDetail{
		{CreditType: 2, GrantedAmount: "400.00", GrantedAtMs: 1795452093000},
		{CreditType: 2, GrantedAmount: "100.00", GrantedAtMs: 1795452093000}, // 同日再发放一次
	}
	got := sumMiniMaxSignins(details)
	if len(got) != 1 {
		t.Fatalf("同日应合并为 1 条，实际 %d", len(got))
	}
	if got[0].Points != 500 {
		t.Fatalf("合并后积分应为 500，实际 %d", got[0].Points)
	}
}
