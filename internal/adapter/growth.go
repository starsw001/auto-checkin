package adapter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 成长中心（Growth Center）是 WorkBuddy/CodeBuddy 的活动中心：
// 领旅行礼物、领任务/领任务奖、断登补登、连登奖励兑换、开盲盒抽奖、
// 能量开 Buddy 盲盒、派 Buddy 出发。
//
// 本实现对齐参考项目 workbuddy-auto-signin 的 run_growth：
// 各子步骤彼此独立，一段失败不影响其余领取；认证/权限拒绝才结束整轮。

// growthStepKey 标识成长中心的各子步骤（用于界面展示与测试）。
const (
	stepTravel    = "travel"
	stepTask      = "task"
	stepMakeup    = "makeup"
	stepRedeem    = "redeem"
	stepLottery   = "lottery"
	stepBuddyOpen = "buddy_open"
	stepDepart    = "depart"
)

// GrowthStepStatus 是单个步骤的执行结果。
const (
	GrowthOK   = "ok"   // 成功领到东西
	GrowthSkip = "skip" // 无需执行（已是常态）
	GrowthInfo = "info" // 只是状态说明
	GrowthFail = "fail" // 失败
)

// GrowthStep 是成长中心一个子步骤的结果，用于界面逐条展示。
type GrowthStep struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// GrowthResult 是成长中心一轮跑完的汇总。
type GrowthResult struct {
	Report     string       `json:"report"`
	Credits    int          `json:"credits"`
	Energy     *int         `json:"energy,omitempty"`
	StreakDays *int         `json:"streakDays,omitempty"`
	Idle       bool         `json:"idle"`
	Failures   int          `json:"failures,omitempty"`
	Steps      []GrowthStep `json:"steps"`
}

// makeupMaxPerRun 限制每轮最多补登一张卡（补登会改变连登天数，谨慎处理）。
const makeupMaxPerRun = 1

// growthActivityLaunchDate 是成长中心活动的起始日，早于它的日期不参与补登。
const growthActivityLaunchDate = "2026-06-17"

// RunGrowth 执行一轮成长中心流程并返回逐步骤结果。
func RunGrowth(ctx context.Context, auth Auth) (*GrowthResult, error) {
	if auth.Token == "" {
		return nil, fmt.Errorf("未找到 WorkBuddy 登录态")
	}
	g := &growthRunner{
		ctx:     ctx,
		headers: WorkBuddyHeaders(auth.Token, auth.Extra),
		base:    WorkBuddyEndpoint(auth.Extra) + "/v2/activity/growth",
	}
	return g.run()
}

// growthRunner 承载一轮成长中心执行的状态。
type growthRunner struct {
	ctx     context.Context
	headers map[string]string
	base    string

	parts    []string
	steps    []GrowthStep
	credits  int
	failures int
	success  int
}

// note 记录一个成长中心步骤的结果，并累计成功/失败次数与摘要。
func (g *growthRunner) note(key, name, status, msg string) {
	g.steps = append(g.steps, GrowthStep{Key: key, Name: name, Status: status, Message: msg})
	switch status {
	case GrowthOK:
		g.success++
		g.parts = append(g.parts, msg)
	case GrowthFail:
		g.failures++
		g.parts = append(g.parts, msg)
	default:
		g.parts = append(g.parts, msg)
	}
}

// fail 记录一个失败步骤，是 note(..., GrowthFail, ...) 的便捷封装。
func (g *growthRunner) fail(key, name, msg string) {
	g.note(key, name, GrowthFail, msg)
}

// run 执行一轮成长中心任务：旅行礼物、任务、补登、兑换、盲盒与派 Buddy。
func (g *growthRunner) run() (*GrowthResult, error) {
	travel := ""
	dailyLimit := false

	// --- 1. Buddy 旅行：先领已有礼物，派出放到能量开 Buddy 之后 ---
	code, body := g.get("/buddy/travel/status")
	switch {
	case code == 0:
		g.fail(stepTravel, "旅行礼物", "查旅行状态失败")
	case code == 401 || code == 403:
		return nil, fmt.Errorf("成长中心认证被拒（HTTP %d）：请确认 WorkBuddy 桌面客户端已登录且登录态未过期", code)
	default:
		if !httpOK(code) {
			g.fail(stepTravel, "旅行礼物", fmt.Sprintf("查旅行状态失败：HTTP %d", code))
			break
		}
		m := body
		state, _ := Dig(m, "state").(string)
		switch state {
		case "idle", "traveling", "arrived":
			travel = state
			dailyLimit = asBool(Dig(m, "daily_limit_reached"))
		default:
			g.fail(stepTravel, "旅行礼物", "旅行状态无法识别，跳过开 Buddy 与派出")
		}
		if travel == "arrived" {
			recordID := Dig(m, "record_id")
			cc, cb := g.post("/buddy/travel/claim", map[string]any{"record_id": recordID})
			switch {
			case cc == 401 || cc == 403:
				return nil, fmt.Errorf("认证被拒（HTTP %d）", cc)
			case apiSuccess(cc, cb):
				got := asInt(Dig(cb, "reward_credit"))
				g.credits += got
				g.note(stepTravel, "旅行礼物", GrowthOK, fmt.Sprintf("领旅行礼物 +%d 积分", got))
				travel = "idle" // 领取成功后才允许开 Buddy 或派出
			default:
				g.fail(stepTravel, "旅行礼物", "领旅行礼物失败："+apiMsg(cb, cc))
			}
		}
		if travel == "idle" && dailyLimit {
			g.note(stepTravel, "旅行礼物", GrowthSkip, "今日旅行名额已用完")
		} else if travel == "traveling" {
			loc := "?"
			if l, ok := Dig(m, "location").(map[string]any); ok {
				if n, ok := l["name"].(string); ok {
					loc = n
				}
			}
			eta := formatETA(Dig(m, "arrive_at"), Dig(m, "server_now"))
			g.note(stepTravel, "旅行礼物", GrowthInfo, fmt.Sprintf("Buddy 旅行中（%s%s）", loc, eta))
		}
	}

	// --- 2. 任务：先接单（not_accepted），再领奖（completed） ---
	g.runTasks()

	// --- 3. 补登卡：断登自动补一张，保住连登 ---
	streakBody := g.runMakeup()

	// --- 4. 连登奖励兑换（入门 7 天 / 进阶 14 天 / 巅峰 28 天） ---
	g.runRedeem()

	// --- 5. 盲盒抽奖 ---
	g.runLottery()

	// --- 6. Buddy 盲盒（能量攒够就开） ---
	if travel != "idle" {
		reason := "旅行尚未结束或礼物尚未领到"
		if travel == "" {
			reason = "旅行状态未知"
		}
		g.note(stepBuddyOpen, "Buddy 盲盒", GrowthSkip, "Buddy 盲盒跳过："+reason)
	} else {
		g.runBuddyOpen()
	}

	// --- 6b. 最后派出：既不覆盖在途礼物，也让每天只跑一次的用户有机会开 Buddy ---
	if travel == "idle" && !dailyLimit {
		g.runDepart()
	}

	// --- 7. 能量 & 连签天数（纯展示值） ---
	energy := g.fetchEnergy()
	streakDays := g.fetchStreakDays(streakBody)

	report := "成长中心无可领取项"
	if len(g.parts) > 0 {
		report = strings.Join(g.parts, "；")
	} else if g.failures > 0 {
		report = "成长中心各步骤均失败"
	}
	tail := []string{}
	if energy != nil {
		tail = append(tail, fmt.Sprintf("能量 %d", *energy))
	}
	if streakDays != nil {
		tail = append(tail, fmt.Sprintf("连签 %d 天", *streakDays))
	}
	if g.credits > 0 {
		tail = append(tail, fmt.Sprintf("本次 +共 %d 积分", g.credits))
	}
	if len(tail) > 0 {
		report += "（" + strings.Join(tail, "，") + "）"
	}

	return &GrowthResult{
		Report:     report,
		Credits:    g.credits,
		Energy:     energy,
		StreakDays: streakDays,
		Idle:       g.success == 0 && g.failures == 0,
		Failures:   g.failures,
		Steps:      g.steps,
	}, nil
}

// ---------------------------------------------------------------- 任务

// runTasks 查询任务列表并领取已完成任务的积分奖励。
func (g *growthRunner) runTasks() {
	code, body := g.get("/tasks")
	if code == 401 || code == 403 {
		g.fail(stepTask, "任务", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return
	}
	if !httpOK(code) {
		g.fail(stepTask, "任务", fmt.Sprintf("查任务列表失败：HTTP %d", code))
		return
	}
	m := body
	tasks, _ := Dig(m, "tasks").([]any)
	titles := map[string]string{}
	type pendingTask struct{ code, title string }
	var pending []pendingTask
	var completable []pendingTask

	for _, raw := range tasks {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		code, _ := t["task_code"].(string)
		if code == "" {
			continue
		}
		title, _ := t["title"].(string)
		if title == "" {
			title = code
		}
		titles[code] = title
		locked := asBool(t["locked"])
		status, _ := t["accept_status"].(string)
		switch status {
		case "not_accepted":
			if !locked {
				pending = append(pending, pendingTask{code, title})
			}
		case "completed":
			if !locked {
				completable = append(completable, pendingTask{code, title})
			}
		}
	}

	// 接单：分批提交，body 用复数 task_codes
	for i := 0; i < len(pending); i += 20 {
		end := i + 20
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[i:end]
		codes := make([]string, 0, len(batch))
		for _, t := range batch {
			codes = append(codes, t.code)
		}
		ac, ab := g.post("/tasks/accept", map[string]any{"task_codes": codes})
		if ac == 401 || ac == 403 {
			g.fail(stepTask, "任务", fmt.Sprintf("认证被拒（HTTP %d）", ac))
			return
		}
		results, _ := Dig(ab, "results").([]any)
		if len(results) == 0 {
			results = []any{map[string]any{
				"task_code": codes[0],
				"status":    "ok",
				"message":   Dig(ab, "msg"),
			}}
		}
		for _, raw := range results {
			r, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			rc, _ := r["task_code"].(string)
			title := titles[rc]
			if title == "" {
				title = rc
			}
			status, _ := r["status"].(string)
			if status == "error" {
				msg, _ := r["message"].(string)
				if msg == "" {
					msg = fmt.Sprintf("HTTP %d", ac)
				}
				g.fail(stepTask, "任务", fmt.Sprintf("领取任务「%s」失败：%s", title, msg))
			} else {
				g.note(stepTask, "任务", GrowthOK, fmt.Sprintf("领取任务「%s」（进度开始计）", title))
			}
		}
	}

	// 领奖：只有 completed 才发奖，且走独立路径
	for _, t := range completable {
		cc, cb := g.post("/tasks/"+t.code+"/claim", map[string]any{})
		if cc == 401 || cc == 403 {
			g.fail(stepTask, "任务奖", fmt.Sprintf("认证被拒（HTTP %d）", cc))
			return
		}
		if httpOK(cc) && !asBool(Dig(cb, "already_claimed")) {
			rc := firstInt(cb, "credit", 0)
			re := firstInt(cb, "energy", 0)
			g.credits += rc
			g.note(stepTask, "任务奖", GrowthOK,
				fmt.Sprintf("领任务奖「%s」+credit%d+energy%d", t.title, rc, re))
		} else if httpOK(cc) {
			g.note(stepTask, "任务奖", GrowthSkip, fmt.Sprintf("任务奖「%s」已领过", t.title))
		} else {
			g.fail(stepTask, "任务奖", fmt.Sprintf("领任务奖「%s」失败：%s", t.title, apiMsg(cb, cc)))
		}
	}
}

// ---------------------------------------------------------------- 补登

// runMakeup 断登自动补登一张卡，返回 /streak 响应供后面复用。
func (g *growthRunner) runMakeup() map[string]any {
	code, body := g.get("/streak")
	if code == 401 || code == 403 {
		g.fail(stepMakeup, "补登卡", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return nil
	}
	if !httpOK(code) {
		g.fail(stepMakeup, "补登卡", fmt.Sprintf("查连登状态失败：HTTP %d", code))
		return nil
	}
	m := body
	cards := 0
	switch v := Dig(m, "makeup_cards").(type) {
	case map[string]any:
		cards = asInt(v["balance"])
	case float64:
		cards = asInt(v)
	case int:
		cards = v
	}
	if cards <= 0 {
		g.note(stepMakeup, "补登卡", GrowthSkip, "没有可用的补登卡")
		return m
	}
	hcode, hbody := g.get("/heatmap")
	if hcode == 401 || hcode == 403 {
		g.fail(stepMakeup, "补登卡", fmt.Sprintf("认证被拒（HTTP %d）", hcode))
		return m
	}
	if !httpOK(hcode) {
		g.fail(stepMakeup, "补登卡", fmt.Sprintf("查补登日历失败：HTTP %d", hcode))
		return m
	}
	dates, err := makeupCandidates(m, hbody)
	if err != nil {
		g.fail(stepMakeup, "补登卡", "补登日历数据异常："+err.Error())
		return m
	}
	if len(dates) == 0 {
		g.note(stepMakeup, "补登卡", GrowthSkip, "没有需要补登的断登日期")
		return m
	}
	limit := cards
	if limit > makeupMaxPerRun {
		limit = makeupMaxPerRun
	}
	madeUp := 0
	for _, d := range dates[:limit] {
		uc, ub := g.post("/makeup-cards/use", map[string]any{"target_date": d})
		if uc == 401 || uc == 403 {
			g.fail(stepMakeup, "补登卡", fmt.Sprintf("认证被拒（HTTP %d）", uc))
			return m
		}
		if apiSuccess(uc, ub) {
			cards--
			madeUp++
			left := cards
			switch v := Dig(ub, "makeup_cards").(type) {
			case map[string]any:
				left = asInt(v["balance"])
			case float64:
				left = asInt(v)
			}
			if left < 0 {
				left = 0
			}
			g.note(stepMakeup, "补登卡", GrowthOK, fmt.Sprintf("补登 %s（剩 %d 张卡）", d, left))
			cards = left
		} else {
			msg, _ := Dig(ub, "msg").(string)
			if uc == 400 && strings.EqualFold(strings.TrimSpace(msg), "date is not broken, no makeup needed") {
				g.note(stepMakeup, "补登卡", GrowthSkip, d+" 已活跃或已补登，无需再次补登")
				break
			}
			g.fail(stepMakeup, "补登卡", fmt.Sprintf("补登 %s 失败：%s", d, msg))
			break
		}
	}
	if madeUp > 0 && len(dates) > madeUp && cards > 0 {
		g.note(stepMakeup, "补登卡", GrowthInfo,
			fmt.Sprintf("另有 %d 天可补、剩 %d 张卡，下轮继续", len(dates)-madeUp, cards))
	}
	return m
}

// makeupCandidates 从活跃日历里挑出断登日期（最近的优先）。
//
// makeup_dates 是已经补登过的历史，不能当待办；真正的断点来自 /heatmap 里
// score == 0 的日期。数据结构异常时直接报错，不能靠猜测消耗补登卡。
func makeupCandidates(streakBody, heatmapBody map[string]any) ([]string, error) {
	todayObj, ok := Dig(heatmapBody, "today").(map[string]any)
	if !ok {
		return nil, fmt.Errorf("活跃日历缺少服务端日期")
	}
	today, err := parseDate(todayObj["date"])
	if err != nil {
		return nil, err
	}
	launch, err := parseDate(Dig(streakBody, "launch_date"))
	if err != nil {
		return nil, err
	}
	start := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	if launch.After(start) {
		start = launch
	}
	activityStart, _ := parseDate(growthActivityLaunchDate)
	if activityStart.After(start) {
		start = activityStart
	}
	streakObj, ok := Dig(streakBody, "streak").(map[string]any)
	if !ok {
		return nil, fmt.Errorf("连登状态格式无效")
	}
	madeUp := map[string]bool{}
	if raw, ok := streakObj["makeup_dates"].([]any); ok {
		for _, v := range raw {
			d, err := parseDate(v)
			if err != nil {
				return nil, err
			}
			madeUp[d.Format("2006-01-02")] = true
		}
	}
	cells, ok := Dig(heatmapBody, "cells").([]any)
	if !ok {
		return nil, fmt.Errorf("活跃日历缺少日期列表")
	}
	scores := map[string]float64{}
	for _, raw := range cells {
		cell, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("活跃日历记录格式无效")
		}
		d, err := parseDate(cell["date"])
		if err != nil {
			return nil, err
		}
		score, ok := cell["score"].(float64)
		if !ok || math.IsInf(score, 0) || math.IsNaN(score) || score < 0 {
			return nil, fmt.Errorf("活跃日历分数无效")
		}
		key := d.Format("2006-01-02")
		if prev, exists := scores[key]; exists && prev != score {
			return nil, fmt.Errorf("活跃日历同一日期的记录冲突")
		}
		scores[key] = score
	}
	todayKey := today.Format("2006-01-02")
	var out []string
	for key, score := range scores {
		if key < start.Format("2006-01-02") || key >= todayKey {
			continue
		}
		if score != 0 || madeUp[key] {
			continue
		}
		out = append(out, key)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// ---------------------------------------------------------------- 连登兑换

// redeemTier 是一档连登奖励。
type redeemTier struct {
	tier      string // 档位标识："7d"/"14d"/"28d"
	statusKey string // /redeem/summary 里的状态字段前缀
	label     string // 展示名
	days      int    // 兜底重试时退回的旧写法
}

var redeemTiers = []redeemTier{
	{"7d", "starter", "入门", 7},
	{"14d", "advanced", "进阶", 14},
	{"28d", "legendary", "巅峰", 28},
}

// runRedeem 查询连登兑换项并兑换可用奖励。
func (g *growthRunner) runRedeem() {
	code, body := g.get("/redeem/summary")
	if code == 401 || code == 403 {
		g.fail(stepRedeem, "连登兑换", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return
	}
	if !httpOK(code) {
		g.fail(stepRedeem, "连登兑换", fmt.Sprintf("查连登兑换失败：HTTP %d", code))
		return
	}
	m := body
	for _, t := range redeemTiers {
		status, _ := Dig(m, t.statusKey+"_status").(string)
		if status == "" || status == "claimed" || status == "locked" {
			continue
		}
		cc, cb := g.post("/redeem", map[string]any{
			"tier":         t.tier,
			"client_token": clientToken(),
		})
		// 档位标识不被认识时退回天数再试一次：这类 400 发生在参数校验阶段，
		// 服务端没兑换任何东西，重试不会重复领取。
		if isUnknownTier(cc, cb) {
			cc, cb = g.post("/redeem", map[string]any{
				"tier":         t.days,
				"client_token": clientToken(),
			})
		}
		// 403「连登天数不足」是业务常态，必须先于认证判断处理。
		if isTierLocked(cc, cb) {
			g.note(stepRedeem, "连登兑换", GrowthSkip,
				fmt.Sprintf("连登兑换「%s」未解锁（连登天数不足）", t.label))
			continue
		}
		if cc == 401 || cc == 403 {
			g.fail(stepRedeem, "连登兑换", fmt.Sprintf("认证被拒（HTTP %d）", cc))
			return
		}
		if httpOK(cc) {
			g.credits += asInt(Dig(cb, "credit_granted"))
			g.note(stepRedeem, "连登兑换", GrowthOK,
				fmt.Sprintf("连登兑换「%s」%s", t.label, redeemRewardDesc(cb, t.tier)))
		} else {
			g.fail(stepRedeem, "连登兑换",
				fmt.Sprintf("连登兑换「%s」失败：%s", t.label, apiMsg(cb, cc)))
		}
	}
}

// ---------------------------------------------------------------- 盲盒

// runLottery 查询并消耗抽奖机会，开启盲盒。
func (g *growthRunner) runLottery() {
	code, body := g.get("/lottery/chances")
	if code == 401 || code == 403 {
		g.fail(stepLottery, "开盲盒", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return
	}
	if !httpOK(code) {
		g.fail(stepLottery, "开盲盒", fmt.Sprintf("查抽奖机会失败：HTTP %d", code))
		return
	}
	chances := asInt(Dig(body, "balance"))
	if chances <= 0 {
		g.note(stepLottery, "开盲盒", GrowthSkip, "暂无抽奖机会")
		return
	}
	dc, db := g.post("/lottery/draw", map[string]any{"client_token": clientToken()})
	if dc == 401 || dc == 403 {
		g.fail(stepLottery, "开盲盒", fmt.Sprintf("认证被拒（HTTP %d）", dc))
		return
	}
	if httpOK(dc) {
		prize, _ := Dig(db, "prize_name").(string)
		if prize == "" {
			prize, _ = Dig(db, "prize").(string)
		}
		if prize == "" {
			prize = "未知"
		}
		if asBool(Dig(db, "need_address")) || asBool(Dig(db, "require_address")) {
			prize += "（实物奖，需到成长中心填写收件信息）"
		}
		g.note(stepLottery, "开盲盒", GrowthOK, "开盲盒获得："+prize)
		if chances > 1 {
			g.note(stepLottery, "开盲盒", GrowthInfo, fmt.Sprintf("还剩 %d 次抽奖机会，下轮继续", chances-1))
		}
		return
	}
	msg, _ := Dig(db, "msg").(string)
	if isNoChance(msg) {
		g.note(stepLottery, "开盲盒", GrowthSkip, "开盲盒："+msg)
		return
	}
	g.fail(stepLottery, "开盲盒", "开盲盒失败："+apiMsg(db, dc))
}

// runBuddyOpen 查询 Buddy 能量，在满足条件时开启 Buddy 盲盒。
func (g *growthRunner) runBuddyOpen() {
	code, body := g.get("/buddy/quota")
	if code == 401 || code == 403 {
		g.fail(stepBuddyOpen, "Buddy 盲盒", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return
	}
	if !httpOK(code) {
		g.fail(stepBuddyOpen, "Buddy 盲盒", fmt.Sprintf("查 Buddy 能量失败：HTTP %d", code))
		return
	}
	m := body
	affordable := asInt(Dig(m, "affordable"))
	maxOpen := asInt(Dig(m, "max_open_count"))
	if maxOpen <= 0 {
		maxOpen = 1
	}
	if affordable <= 0 {
		g.note(stepBuddyOpen, "Buddy 盲盒", GrowthSkip, "能量不足，暂不能开 Buddy 盲盒")
		return
	}
	count := affordable
	if count > maxOpen {
		count = maxOpen
	}
	oc, ob := g.post("/buddy/open", map[string]any{
		"count":        count,
		"client_token": clientToken(),
	})
	if oc == 401 || oc == 403 {
		g.fail(stepBuddyOpen, "Buddy 盲盒", fmt.Sprintf("认证被拒（HTTP %d）", oc))
		return
	}
	if httpOK(oc) {
		name, _ := Dig(ob, "buddy").(string)
		if name == "" {
			name, _ = Dig(ob, "name").(string)
		}
		if name == "" {
			name = "新 Buddy"
		}
		g.note(stepBuddyOpen, "Buddy 盲盒", GrowthOK, fmt.Sprintf("开 Buddy 盲盒 ×%d（%s）", count, name))
		return
	}
	g.fail(stepBuddyOpen, "Buddy 盲盒", "开 Buddy 盲盒失败："+apiMsg(ob, oc))
}

// runDepart 在 Buddy 空闲时派它去旅行，便于后续领取旅行礼物。
func (g *growthRunner) runDepart() {
	code, body := g.get("/buddy/travel/config")
	if code == 401 || code == 403 {
		g.fail(stepDepart, "派 Buddy", fmt.Sprintf("认证被拒（HTTP %d）", code))
		return
	}
	if !httpOK(code) {
		g.fail(stepDepart, "派 Buddy", fmt.Sprintf("查旅行配置失败：HTTP %d", code))
		return
	}
	locs, _ := Dig(body, "locations").([]any)
	if len(locs) == 0 {
		g.note(stepDepart, "派 Buddy", GrowthSkip, "没有可用的旅行目的地")
		return
	}
	first, ok := locs[0].(map[string]any)
	if !ok {
		g.note(stepDepart, "派 Buddy", GrowthSkip, "旅行目的地格式异常")
		return
	}
	dc, db := g.post("/buddy/travel/depart", map[string]any{"location_id": first["id"]})
	msg, _ := Dig(db, "msg").(string)
	if dc == 403 && strings.EqualFold(strings.TrimSpace(msg), "no active buddy") {
		g.note(stepDepart, "派 Buddy", GrowthSkip, "派 Buddy 跳过：尚未领养 Buddy")
		return
	}
	if dc == 401 || dc == 403 {
		g.fail(stepDepart, "派 Buddy", fmt.Sprintf("认证被拒（HTTP %d）", dc))
		return
	}
	if apiSuccess(dc, db) {
		locName := "?"
		locDur := any(nil)
		if l, ok := Dig(db, "location").(map[string]any); ok {
			if n, ok := l["name"].(string); ok {
				locName = n
			}
			locDur = l["duration_hours"]
		}
		// 与参考实现一致：顶层 duration_hours 缺失或为 0 时，回落到目的地里的值。
		dur := Dig(db, "duration_hours")
		if v, ok := toFloat(dur); !ok || v == 0 {
			dur = locDur
		}
		if v, ok := toFloat(dur); !ok || v == 0 {
			// 服务端的旅行时长在 1~4 小时之间随机，有时不返回具体值。
			dur = "1~4"
		}
		g.note(stepDepart, "派 Buddy", GrowthOK,
			fmt.Sprintf("派 Buddy 去%s（%v 小时后回）", locName, dur))
		return
	}
	g.fail(stepDepart, "派 Buddy", "派 Buddy 失败："+apiMsg(db, dc))
}

// ---------------------------------------------------------------- 展示值

// fetchEnergy 查询当前 Buddy 能量，查询失败返回 nil。
func (g *growthRunner) fetchEnergy() *int {
	code, body := g.get("/energy")
	if !httpOK(code) {
		return nil
	}
	v := asInt(Dig(body, "balance"))
	return &v
}

// fetchStreakDays 从连登状态响应中解析连续签到天数。
func (g *growthRunner) fetchStreakDays(streakBody map[string]any) *int {
	m := streakBody
	if m == nil {
		code, body := g.get("/streak")
		if !httpOK(code) {
			return nil
		}
		m = body
	}
	s, ok := Dig(m, "streak").(map[string]any)
	if !ok {
		return nil
	}
	days := asInt(s["days"])
	return &days
}

// ---------------------------------------------------------------- HTTP 封装

// get 发一次 GET 请求。返回 HTTP 状态码（0 表示网络失败）与响应体。
func (g *growthRunner) get(path string) (int, map[string]any) {
	resp, body, err := DoRequest(g.ctx, "GET", g.base+path, g.headers, nil, 2)
	if err != nil {
		return 0, nil
	}
	return resp.StatusCode, decodeMap(body)
}

// post 发一次 POST 请求（JSON body）。
func (g *growthRunner) post(path string, payload map[string]any) (int, map[string]any) {
	data, _ := json.Marshal(payload)
	resp, body, err := DoRequest(g.ctx, "POST", g.base+path, g.headers, data, 2)
	if err != nil {
		return 0, nil
	}
	return resp.StatusCode, decodeMap(body)
}

// ---------------------------------------------------------------- 小工具

// decodeMap 把响应体解成 map（失败时返回空 map，不 panic）。
func decodeMap(body []byte) map[string]any {
	if len(body) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return map[string]any{}
	}
	return m
}

// httpOK 判断 HTTP 状态是否在 2xx 区间。
//
// 注意：growthRunner.get/post 返回的是 **HTTP 状态码**（网络失败时为 0），
// 不是「业务成功标记」。判断成功必须用 2xx 区间，不能拿 code == 0 当成功。
func httpOK(code int) bool {
	return code >= 200 && code < 300
}

// apiSuccess 同时看 HTTP 状态与业务码，避免把业务失败当成成功。
func apiSuccess(code int, body map[string]any) bool {
	if code < 200 || code >= 300 {
		return false
	}
	if c, ok := body["code"]; ok {
		if f, isNum := c.(float64); isNum && int(f) != 0 {
			return false
		}
	}
	return true
}

// apiMsg 提取业务错误文案。
func apiMsg(body map[string]any, code int) string {
	if m, ok := body["msg"].(string); ok && m != "" {
		return m
	}
	if m, ok := body["error"].(string); ok && m != "" {
		return m
	}
	return fmt.Sprintf("HTTP %d", code)
}

// asInt 把可能是字符串/数字的值安全转成 int。
func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		if math.IsInf(n, 0) || math.IsNaN(n) {
			return 0
		}
		return int(n)
	case int:
		return n
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil && !math.IsInf(f, 0) {
			return int(f)
		}
	}
	return 0
}

// asBool 读取布尔字段（缺失时返回 false）。
func asBool(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

// firstInt 优先取响应里的实际数值，挖不到才用回落值。
func firstInt(body map[string]any, key string, fallback int) int {
	if v := Dig(body, key); v != nil {
		return asInt(v)
	}
	return fallback
}

// dateRe 只接受 YYYY-MM-DD。
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// parseDate 解析 YYYY-MM-DD 日期。
func parseDate(v any) (time.Time, error) {
	s, ok := v.(string)
	if !ok || !dateRe.MatchString(s) {
		return time.Time{}, fmt.Errorf("日期格式无效")
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("日期格式无效")
	}
	return t, nil
}

// clientToken 生成活动接口要求的防重放 token（官方前端用 u-<uuid>）。
func clientToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "u-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return "u-" + h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// isNoChance 判断抽奖失败是否只是"没有次数"——这是常态，不是故障。
func isNoChance(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "" {
		return false
	}
	if strings.Contains(m, "insufficient") || strings.Contains(m, "not enough") {
		return strings.Contains(m, "chance") || strings.Contains(m, "balance")
	}
	return strings.Contains(m, "no chance")
}

// isUnknownTier 判断是否因为"tier 这个值本身不认识"被拒。
func isUnknownTier(code int, body map[string]any) bool {
	if code != 400 {
		return false
	}
	m := strings.ToLower(apiMsg(body, code))
	return strings.Contains(m, "tier") &&
		(strings.Contains(m, "unknown") || strings.Contains(m, "unsupported") || strings.Contains(m, "invalid"))
}

// isTierLocked 判断是否只是连登天数不足（业务常态）。
func isTierLocked(code int, body map[string]any) bool {
	if code != 403 {
		return false
	}
	m := apiMsg(body, code)
	return strings.Contains(m, "天数不足") || strings.Contains(m, "不足")
}

// redeemRewards 是各档连登奖励的官方文案（服务端没给明细时的回落）。
var redeemRewards = map[string]string{
	"7d":  "+2 能量 +1 补登卡 +1 次抽奖",
	"14d": "+50 积分 +3 能量 +1 补登卡 +1 次抽奖",
	"28d": "+150 积分 +5 能量 +1 补登卡 +1 次抽奖",
}

// redeemRewardDesc 兑换成功的奖励描述：优先拼服务端实发的 *_granted。
func redeemRewardDesc(body map[string]any, tier string) string {
	bits := []string{}
	for _, item := range []struct {
		key  string
		name string
	}{
		{"credit_granted", "积分"},
		{"energy_granted", "能量"},
		{"cards_granted", "补登卡"},
		{"chances_granted", "次抽奖"},
	} {
		if v := asInt(Dig(body, item.key)); v > 0 {
			bits = append(bits, fmt.Sprintf("+%d %s", v, item.name))
		}
	}
	if len(bits) > 0 {
		return "（" + strings.Join(bits, " ") + "）"
	}
	if s, ok := redeemRewards[tier]; ok {
		return "（" + s + "）"
	}
	return "（奖励已到账）"
}

// formatETA 把服务端时间戳换算成"还有多久回来"，任何异常都返回空串
// （纯展示信息，绝不能因此让整轮失败）。
func formatETA(arriveAt, serverNow any) string {
	a, ok1 := toFloat(arriveAt)
	s, ok2 := toFloat(serverNow)
	if !ok1 || !ok2 {
		return ""
	}
	left := a - s
	if math.IsInf(left, 0) || math.IsNaN(left) {
		return ""
	}
	if left <= 0 {
		return "，已到达待领取"
	}
	minutes := int(math.Round(left / 60.0))
	if minutes < 60 {
		if minutes < 1 {
			minutes = 1
		}
		return fmt.Sprintf("，约 %d 分钟后回", minutes)
	}
	return fmt.Sprintf("，约 %.1f 小时后回", left/3600.0)
}

// toFloat 把数值安全转成 float64。
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsInf(n, 0) || math.IsNaN(n) {
			return 0, false
		}
		return n, true
	case int:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}
