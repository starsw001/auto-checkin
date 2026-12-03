package app

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"auto-checkin/adapters"
	"auto-checkin/internal/adapter"
	"auto-checkin/internal/credential"
)

// workBuddyUsagePath 是 WorkBuddy「积分明细 → 消耗明细」使用的接口。
// 个人版返回 data.data[]，分页用 pageNum/pageSize + data.total。
const workBuddyUsagePath = "/billing/meter/get-user-request-usage"

// workBuddyResourcePath 返回逐笔积分包的 ExpiredTime，用于精确到期提醒。
const workBuddyResourcePath = "/v2/billing/meter/get-user-resource"

// RefreshCreditDetails 刷新全部平台的积分明细。
//
// WorkBuddy / 智谱有专属实现（响应结构差异大），其余平台统一走
// adapter.FetchOtherCreditDetails。登录态读取失败时保留上一次的有效快照，
// 避免因为临时会话问题把界面上的历史数据清空。
func RefreshCreditDetails(ctx context.Context) {
	adapters.RegisterAll()
	prov := &credential.MultiProvider{CookieDir: "cookies"}
	cached := adapter.LoadCreditDetails()
	for _, a := range adapter.All() {
		name := a.Name()
		auth, err := prov.Resolve(ctx, a)
		// Qoder 的网页会话不走桌面令牌，但同样能查积分明细，不能当成未登录。
		qoderWebOnly := name == "Qoder CN" && auth.Token == "" && adapter.HasQoderWebSession()
		if (err != nil || auth.Token == "") && !qoderWebOnly {
			// 专属平台本来就需要 token；读不到时不动旧缓存。
			if name == growthProduct || name == "智谱清言" {
				continue
			}
			if old, ok := cached[name]; ok && old.Available {
				continue
			}
			adapter.SaveCreditDetails(adapter.CreditDetails{
				Product: name, Source: "统一积分明细", Error: "未读取到登录态，请重新登录该平台",
			})
			continue
		}
		var d adapter.CreditDetails
		switch name {
		case growthProduct:
			d = fetchWorkBuddyCreditDetails(ctx, auth)
		case "智谱清言":
			d = fetchZhipuCreditDetails(ctx, auth)
		default:
			d = adapter.FetchOtherCreditDetails(ctx, name, auth)
		}
		adapter.SaveCreditDetails(d)
	}
}

// fetchZhipuCreditDetails 抓智谱的积分概览与消耗/获得明细。
// 明细来自 /member/score_record（record_type=consume|get），
// 余额来自 member_info（left_score，单位为「分」，除以 100 得到积分）。
func fetchZhipuCreditDetails(ctx context.Context, auth adapter.Auth) adapter.CreditDetails {
	out := adapter.CreditDetails{Product: "智谱清言", Source: "智谱清言积分明细"}
	// 概览：账户余额 + 规则文案（客户端左下角「今日登录奖励」说明）。
	if info, err := adapter.FetchMemberInfo(ctx, auth.Token); err == nil && info != nil {
		out.TotalCredits = info.Balance
		out.PackageName = info.Nickname
		out.SharedNote = info.UID
		if info.Balance != "" {
			out.Overview = append(out.Overview, adapter.CreditGroup{
				Name: "可用积分", Remaining: info.Balance, Total: info.Balance,
				Kind: "balance",
			})
		}
	}
	// 明细：消耗 + 获得各取最多 5 页（150 条），覆盖客户端「近 90 天」窗口。
	var nextDate string
	var earliest time.Time
	now := time.Now()
	for _, rt := range []struct{ kind, recordType string }{
		{"expense", "consume"}, {"income", "get"},
	} {
		page, err := adapter.FetchZhipuScoreRecords(ctx, auth, rt.recordType, 5)
		if err != nil {
			if out.Error == "" {
				out.Error = "积分明细查询失败：" + err.Error()
			}
			continue
		}
		if page.NextSendDate != "" {
			nextDate = page.NextSendDate
		}
		for _, rec := range page.Records {
			entry := adapter.CreditDetailEntry{
				ID: rec.ID, Time: rec.CreatedAt.Format("2006-01-02 15:04:05"),
				Title: rec.Title, Amount: rec.Amount, Kind: rt.kind,
				Remark: rec.Remark,
			}
			if !rec.ExpiredAt.IsZero() {
				entry.ExpireAt = rec.ExpiredAt.Format("2006-01-02 15:04:05")
				// 未过期批次里最早到期的，作为精确有效期写入缓存（优先于规则推算）。
				if rec.ExpiredAt.After(now) && (earliest.IsZero() || rec.ExpiredAt.Before(earliest)) {
					earliest = rec.ExpiredAt
				}
			}
			out.Entries = append(out.Entries, entry)
		}
	}
	if !earliest.IsZero() {
		adapter.SaveCreditExpiry("智谱清言", earliest.Format("2006-01-02 15:04"),
			"积分明细逐笔到期（score_record.expired_at 精确时间）")
	}
	if nextDate != "" {
		out.SharedNote = "下次积分到账：" + nextDate
	}
	// 按时间倒序，和客户端一致。
	sort.SliceStable(out.Entries, func(i, j int) bool { return out.Entries[i].Time > out.Entries[j].Time })
	out.Available = len(out.Entries) > 0 || len(out.Overview) > 0
	return out
}

// CreditDetailsJSON 返回全部平台的积分明细（只读缓存，界面刷新时由上层触发更新）。
func CreditDetailsJSON() []adapter.CreditDetails {
	cached := adapter.LoadCreditDetails()
	out := make([]adapter.CreditDetails, 0, len(cached))
	for _, a := range adapter.All() {
		if d, ok := cached[a.Name()]; ok {
			out = append(out, d)
		}
	}
	return out
}

// fetchWorkBuddyCreditDetails 抓 WorkBuddy 的积分概览与消耗明细。
func fetchWorkBuddyCreditDetails(ctx context.Context, auth adapter.Auth) adapter.CreditDetails {
	out := adapter.CreditDetails{Product: growthProduct, Source: "WorkBuddy 积分用量页"}
	h := adapter.WorkBuddyHeaders(auth.Token, auth.Extra)
	base := adapter.WorkBuddyEndpoint(auth.Extra)
	now := time.Now()
	start := now.AddDate(0, 0, -30).Format("2006-01-02 15:04:05")
	end := now.Format("2006-01-02 15:04:05")

	// 1) 消耗明细：最多 10 页 × 100 条，足够覆盖近 30 天。
	total := -1
	fetched := 0
	for page := 1; page <= 10; page++ {
		body, _ := json.Marshal(map[string]any{
			"startTime": start, "endTime": end,
			"pageNum": page, "pageSize": 100,
		})
		st, raw, err := adapter.DoRequest(ctx, "POST", base+workBuddyUsagePath, h, body, 2)
		if err != nil || st == nil || st.StatusCode >= 400 {
			if out.Error == "" {
				out.Error = "消耗明细查询失败"
				if err != nil {
					out.Error += "：" + err.Error()
				}
			}
			break
		}
		var resp map[string]any
		if json.Unmarshal(raw, &resp) != nil {
			out.Error = "消耗明细响应解析失败"
			break
		}
		if code := detailInt(resp["code"]); code != 0 {
			out.Error = "消耗明细返回错误码 " + strconv.Itoa(code)
			break
		}
		data := detailMap(resp["data"])
		if total < 0 {
			total = detailInt(data["total"])
		}
		items := detailArray(data["data"])
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			m := detailMap(it)
			if len(m) == 0 {
				continue
			}
			out.Entries = append(out.Entries, adapter.CreditDetailEntry{
				ID:     detailStr(m["requestId"]),
				Time:   detailStr(m["requestTime"]),
				Title:  adapter.CleanDetailTitle(detailStr(m["inputTrunc"])),
				Amount: detailAmount(m["credit"]),
				Model:  detailStr(m["model"]),
				Kind:   "expense",
				Client: detailStr(m["client"]),
				App:    detailStr(m["appType"]),
			})
		}
		fetched += len(items)
		if total >= 0 && fetched >= total || len(items) < 100 {
			break
		}
	}

	// 2) 解析逐笔积分包，供概览时间标签与精确到期提醒共用。
	//    未过期的包 ExpiredTime 为空、真实到期在 CycleEndTime；
	//    已过期的包反过来只有 ExpiredTime。两个字段都兼容。
	var accounts []wbAccount
	var earliest time.Time
	if _, raw, err := adapter.DoRequest(ctx, "POST",
		base+workBuddyResourcePath, h, []byte(`{}`), 2); err == nil {
		var resp map[string]any
		if json.Unmarshal(raw, &resp) == nil {
			for _, acct := range resourceAccounts(resp) {
				am := detailMap(acct)
				if len(am) == 0 {
					continue
				}
				remain := detailFloat(am["CycleCapacityRemainPrecise"])
				if remain <= 0 {
					remain = detailFloat(am["CycleCapacityRemain"])
				}
				accounts = append(accounts, wbAccount{
					remain:  remain,
					total:   detailFloat(am["CycleCapacitySizePrecise"]),
					start:   detailStr(am["CycleStartTime"]),
					end:     detailStr(am["CycleEndTime"]),
					expired: detailStr(am["ExpiredTime"]),
				})
				if remain <= 0 {
					continue
				}
				expire := detailStr(am["ExpiredTime"])
				if expire == "" {
					expire = detailStr(am["CycleEndTime"])
				}
				if expire == "" {
					continue
				}
				t, err := time.ParseInLocation("2006-01-02 15:04:05", expire, time.Local)
				if err != nil || !t.After(now) {
					continue
				}
				if earliest.IsZero() || t.Before(earliest) {
					earliest = t
				}
			}
		}
	}
	if !earliest.IsZero() {
		adapter.SaveCreditExpiry(growthProduct, earliest.Format("2006-01-02 15:04"),
			"平台奖励积分逐笔到期（资源包接口精确时间）")
	}

	// 3) 积分概览：套餐基础 / 赠送 / 加量包 / 平台奖励四组。
	if _, raw, err := adapter.DoRequest(ctx, "POST",
		base+"/billing/meter/get-user-resource-summary", h, []byte(`{}`), 2); err == nil {
		var resp map[string]any
		if json.Unmarshal(raw, &resp) == nil {
			data := detailMap(resp["data"])
			out.TotalCredits = formatCreditBalance(data["TotalCredits"])
			out.PackageName = detailStr(data["SubscriptionPackageName"])
			out.SharedNote = "已加入 Buddy One，可共享 WorkBuddy 积分"
			groups := detailArray(adapter.Dig(resp, "CreditGroups"))
			if len(groups) == 0 {
				groups = detailArray(data["CreditGroups"])
			}
			for _, g := range groups {
				gm := detailMap(g)
				name := detailStr(gm["Name"])
				if name == "" {
					continue
				}
				group := adapter.CreditGroup{
					Name:      name,
					Kind:      detailStr(gm["Kind"]),
					Remaining: formatCreditBalance(gm["CycleRemainCapacity"]),
					Total:     formatCreditBalance(gm["CycleTotalCapacity"]),
					Used:      formatCreditBalance(gm["CycleUsedCapacity"]),
				}
				if totalF := detailFloat(gm["CycleTotalCapacity"]); totalF > 0 {
					pct := detailFloat(gm["CycleRemainCapacity"]) / totalF * 100
					group.RemainPct = strconv.FormatFloat(pct, 'f', 0, 64)
				}
				// 套餐基础积分显示「下次刷新时间」（月度重置）；
				// 平台奖励 / 加量包显示「最近到期时间」（逐笔最早到期）。
				if group.Kind == "plan_base" {
					group.RefreshTime = basePlanRefresh(accounts)
				} else {
					group.ExpireTime = earliest.Format("2006-01-02 15:04:05")
				}
				out.Overview = append(out.Overview, group)
			}
		}
	}

	out.Available = len(out.Entries) > 0 || len(out.Overview) > 0
	return out
}

// wbAccount 是资源包接口里一个逐笔积分账户的关键字段。
type wbAccount struct {
	remain  float64
	total   float64
	start   string
	end     string
	expired string
}

// basePlanRefresh 找出套餐基础积分的「下次刷新时间」：
// 月度周期账户的 CycleStartTime 为月初 00:00:00、CycleEndTime 为月末 23:59:5x。
func basePlanRefresh(accounts []wbAccount) string {
	for _, a := range accounts {
		if strings.Contains(a.start, "-01 00:00:00") && strings.Contains(a.end, "23:59:") {
			return a.end
		}
	}
	return ""
}

// ---------------------------------------------------------------- 解析小工具

// resourceAccounts 兼容资源包接口 data.Response.Data.Accounts 的嵌套结构。
func resourceAccounts(resp map[string]any) []any {
	data := detailMap(resp["data"])
	inner := detailMap(detailMap(data["Response"])["Data"])
	if accts := detailArray(inner["Accounts"]); len(accts) > 0 {
		return accts
	}
	return detailArray(adapter.Dig(resp, "Accounts"))
}

func detailMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func detailArray(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func detailStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func detailFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func detailInt(v any) int { return int(detailFloat(v)) }

// detailAmount 固定两位小数，与客户端「消耗明细」里的 0.00 / 12.50 一致。
func detailAmount(v any) string {
	return strconv.FormatFloat(detailFloat(v), 'f', 2, 64)
}
