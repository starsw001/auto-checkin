package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 本文件把其余平台的积分概览与流水映射到统一的 CreditDetails 结构。
// 与 WorkBuddy / 智谱的实现分开放，是为了复用 adapter 包内的私有请求头、
// 凭据解析与响应解析函数，同时不把 app 层变成平台协议的集散地。
//
// 原则：
//   - 只展示平台真实返回的字段；拿不到流水就明确写清楚，不编造明细。
//   - 逐笔过期时间优先写入有效期缓存，供倒计时/提醒使用。
//   - 不保存完整对话内容，标题统一走 CleanDetailTitle。

// FetchOtherCreditDetails 按平台名抓取积分明细。
// 未识别的平台返回一条明确的占位说明，界面不会误以为“查到了”。
func FetchOtherCreditDetails(ctx context.Context, product string, auth Auth) CreditDetails {
	switch product {
	case minimaxProduct:
		return fetchMiniMaxCreditDetails(ctx, auth)
	case "魔搭 ModelScope":
		return fetchModelScopeCreditDetails(ctx, auth)
	case LingxiProductName:
		return fetchLingxiCreditDetails(ctx, auth)
	case RaccoonProductName:
		return fetchRaccoonCreditDetails(ctx, auth)
	case HuaweiProductName:
		return fetchHuaweiCreditDetails(ctx, auth)
	case "百度搭子 DuMate":
		return fetchDuMateCreditDetails(ctx, auth)
	case MeooProductName:
		return fetchMeooCreditDetails(ctx, auth)
	case TraeProductName:
		return fetchTraeCreditDetails(ctx, auth)
	case "Qoder CN":
		return fetchQoderCreditDetails(ctx, auth)
	case astudioProduct:
		return fetchAStudioCreditDetails(ctx, auth)
	case TeleAgentProductName:
		return fetchTeleAgentCreditDetails(ctx, auth)
	default:
		return CreditDetails{Product: product, Source: "统一积分明细",
			Error: "该平台暂未接入积分明细接口"}
	}
}

// cdNumber 返回两位小数的积分文本；非数值返回 "0.00"。
func cdNumber(v any) string {
	return strconv.FormatFloat(numberOf(v), 'f', 2, 64)
}

// cdEntry 构造一条统一明细；标题统一截断，避免把长提示词写进缓存。
func cdEntry(id, timestamp, title, amount, kind, model, remark, expireAt string) CreditDetailEntry {
	return CreditDetailEntry{
		ID:       id,
		Time:     timestamp,
		Title:    CleanDetailTitle(title),
		Amount:   amount,
		Kind:     kind,
		Model:    model,
		Remark:   remark,
		ExpireAt: expireAt,
	}
}

// cdSortEntries 按时间倒序排列，时间格式都是 "2006-01-02 15:04:05" 或 ISO 字符串。
func cdSortEntries(entries []CreditDetailEntry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Time > entries[j].Time })
}

// cdSaveEarliestExpiry 在未过期的到期时间里取最早的一笔写入缓存。
func cdSaveEarliestExpiry(product string, expire string, note string) {
	if expire == "" {
		return
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", expire, time.Local)
	if err != nil {
		t, err = time.Parse(time.RFC3339, expire)
	}
	if err != nil || !t.After(time.Now()) {
		return
	}
	SaveCreditExpiry(product, t.Format("2006-01-02 15:04"), note)
}

// ---------------------------------------------------------------- MiniMax Code

// fetchMiniMaxCreditDetails 映射 /credit/details 的逐笔流水。
// credit_type=2 是签到发放，其它类型按 granted/consumed 判断收入或消耗。
func fetchMiniMaxCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: minimaxProduct, Source: "MiniMax 积分明细"}
	uid := auth.Extra["minimax_uid"]
	token := auth.Token
	if uid == "" || token == "" {
		out.Error = "未找到 MiniMax 登录态"
		return out
	}

	const pageSize = 100
	var details []minimaxCreditDetail
	total := -1
	for page := 1; page <= 10; page++ {
		m, err := minimaxRequestExtra(ctx, minimaxCreditPath, uid, token, "GET", "", map[string]string{
			"page_number": strconv.Itoa(page), "page_size": strconv.Itoa(pageSize),
			"include_expired": "true",
		})
		if err != nil {
			out.Error = "积分明细查询失败：" + err.Error()
			break
		}
		if !respOK(m) {
			out.Error = fmt.Sprintf("积分明细返回错误码 %v", m["base_resp"])
			break
		}
		if v, ok := m["total_count"]; ok {
			total = int(numberOf(v))
		}
		batch := parseMiniMaxCredits(m["details"])
		details = append(details, batch...)
		if len(batch) < pageSize || (total >= 0 && len(details) >= total) {
			break
		}
	}

	now := time.Now()
	var remain float64
	var earliest string
	for _, d := range details {
		granted := parseAmount(d.GrantedAmount)
		consumed := parseAmount(d.ConsumedAmount)
		amount := granted
		kind := "income"
		title := "积分发放"
		typeName := fmt.Sprintf("%d", d.CreditType)
		switch d.CreditType {
		case miniMaxSigninCreditType:
			title = "签到奖励"
			typeName = "签到"
		case 1:
			title = "模型消耗"
			typeName = "消耗"
		}
		if consumed > 0 && granted <= 0 {
			amount = consumed
			kind = "expense"
		}
		ts := ""
		if d.GrantedAtMs > 0 {
			ts = time.UnixMilli(d.GrantedAtMs).Format("2006-01-02 15:04:05")
		}
		expire := ""
		if d.ExpireAtMs > 0 {
			expire = time.UnixMilli(d.ExpireAtMs).Format("2006-01-02 15:04:05")
		}
		out.Entries = append(out.Entries, cdEntry("", ts, title,
			strconv.FormatFloat(amount, 'f', 2, 64), kind, "", "类别："+typeName, expire))
		// 可用余额只算未过期且仍有剩余的条目。
		if d.ExpireAtMs > now.UnixMilli() {
			remain += parseAmount(d.RemainingAmount)
			if expire != "" && (earliest == "" || expire < earliest) && parseAmount(d.RemainingAmount) > 0 {
				earliest = expire
			}
		}
	}
	cdSortEntries(out.Entries)
	if earliest != "" {
		cdSaveEarliestExpiry(out.Product, earliest, "MiniMax 积分逐笔到期（credit/details.expire_at_ms）")
	}
	out.TotalCredits = formatCreditAmount(remain)
	out.PackageName = "MiniMax Code"
	out.Overview = append(out.Overview, CreditGroup{
		Name: "可用积分", Kind: "balance", Remaining: formatCreditAmount(remain),
		Total: formatCreditAmount(remain), ExpireTime: earliest,
	})
	out.Available = len(out.Entries) > 0 || remain > 0
	return out
}

// ---------------------------------------------------------------- 魔搭 ModelScope

// fetchModelScopeCreditDetails 映射 /magicubes/transactions 的流水。
// 实测字段：gmt_created(日期)、type(EARN/EXPIRE/CONSUME)、title、description、
// category、total_amount、expire_at。
func fetchModelScopeCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: "魔搭 ModelScope", Source: "魔搭魔粒收支明细"}
	cookie := auth.Extra["modelscope_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		out.Error = "未找到魔搭登录态"
		return out
	}
	h := modelscopeHeaders(cookie)
	var earliest string
	pageSize := 50
	for page := 1; page <= 5; page++ {
		u := fmt.Sprintf("%s/openapi/v1/magicubes/transactions?page=%d&page_size=%d", modelscopeBase, page, pageSize)
		_, raw, err := DoRequest(ctx, "GET", u, h, nil, 2)
		if err != nil {
			out.Error = "流水查询失败：" + err.Error()
			break
		}
		var resp map[string]any
		if json.Unmarshal(raw, &resp) != nil {
			out.Error = "流水响应解析失败"
			break
		}
		data := modelscopeData(resp)
		records := asArray(data["records"])
		for _, item := range records {
			rec := asMap(item)
			if rec == nil {
				continue
			}
			typ := strings.ToUpper(getStr(rec, "type"))
			amount := numberOf(rec["total_amount"])
			kind := "expense"
			title := getStr(rec, "title")
			if title == "" {
				title = typ
			}
			if typ == "EARN" {
				kind = "income"
			}
			expire := getStr(rec, "expire_at")
			if kind == "income" && expire != "" && (earliest == "" || expire < earliest) {
				if t, e := time.ParseInLocation("2006-01-02 15:04:05", expire, time.Local); e == nil && t.After(time.Now()) {
					earliest = expire
				}
			}
			remark := getStr(rec, "description")
			if cat := getStr(rec, "category"); cat != "" && remark != cat {
				remark = cat + " · " + remark
			}
			date := getStr(rec, "gmt_created")
			if len(date) > 10 {
				date = date[:10]
			}
			out.Entries = append(out.Entries, cdEntry(getStr(rec, "rule_key"), date,
				title, cdNumber(amount), kind, "", strings.TrimSpace(remark), expire))
		}
		if len(records) < pageSize {
			break
		}
	}
	cdSortEntries(out.Entries)
	if earliest != "" {
		cdSaveEarliestExpiry(out.Product, earliest, "魔粒流水逐笔到期（transactions.expire_at）")
	}
	if total, _, err := QueryModelScopeBalance(ctx, cookie); err == nil {
		out.TotalCredits = total
		out.PackageName = "魔搭 ModelScope"
		out.Overview = append(out.Overview, CreditGroup{
			Name: "可用魔粒", Kind: "balance", Remaining: total, Total: total, ExpireTime: earliest,
		})
	}
	out.Available = len(out.Entries) > 0 || out.TotalCredits != ""
	return out
}

// ---------------------------------------------------------------- WPS 灵犀

// fetchLingxiCreditDetails 映射 /credits/transaction/list 与 /credits/balance。
// 实测：topup 是获得（正数）、expense 是消耗（负数）；每条带 expire_time。
func fetchLingxiCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: LingxiProductName, Source: "WPS 灵犀智点明细"}
	cookie := auth.Extra["lingxi_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		out.Error = "未找到灵犀登录态"
		return out
	}
	h := lingxiHeaders(cookie)
	var earliest string
	for page := 1; page <= 5; page++ {
		u := lingxiBase + lingxiTransactionsPath + "?type=all&include_future=false&page=" +
			strconv.Itoa(page) + "&page_size=100"
		_, raw, err := DoRequest(ctx, "GET", u, h, nil, 2)
		if err != nil {
			out.Error = "明细查询失败：" + err.Error()
			break
		}
		var resp map[string]any
		if json.Unmarshal(raw, &resp) != nil {
			out.Error = "明细响应解析失败"
			break
		}
		list := asArray(asMap(resp["data"])["list"])
		for _, item := range list {
			rec := asMap(item)
			if rec == nil {
				continue
			}
			typ := strings.ToLower(getStr(rec, "type"))
			kind := "expense"
			if typ == "topup" {
				kind = "income"
			}
			amount := numberOf(rec["amount"])
			if amount < 0 {
				amount = -amount
			}
			ts := strings.Replace(getStr(rec, "time"), "T", " ", 1)
			if i := strings.Index(ts, "+08:00"); i > 0 {
				ts = ts[:i]
			}
			expire := strings.Replace(getStr(rec, "expire_time"), "T", " ", 1)
			if i := strings.Index(expire, "+08:00"); i > 0 {
				expire = expire[:i]
			}
			if kind == "income" && expire != "" && (earliest == "" || expire < earliest) {
				earliest = expire
			}
			remark := getStr(rec, "remark")
			if src := getStr(rec, "source"); src != "" && src != remark {
				if remark == "" {
					remark = src
				} else {
					remark = strings.TrimSpace(src + " · " + remark)
				}
			}
			id := getStr(rec, "id")
			if id == "" && rec["session_id"] != nil {
				id = fmt.Sprintf("%v", rec["session_id"])
			}
			out.Entries = append(out.Entries, cdEntry(id, ts, getStr(rec, "task_name"),
				cdNumber(amount), kind, getStr(rec, "source"), remark, expire))
		}
		if len(list) < 100 {
			break
		}
	}
	cdSortEntries(out.Entries)
	if earliest != "" {
		cdSaveEarliestExpiry(out.Product, earliest, "灵犀智点逐笔到期（transaction.list.expire_time）")
	}
	// 余额里的 bonus_credits 是权威的分组与总额，逐笔带到期时间。
	_, raw, err := DoRequest(ctx, "GET", lingxiBase+lingxiCreditsPath, h, nil, 2)
	if err == nil {
		var resp map[string]any
		if json.Unmarshal(raw, &resp) == nil {
			data := asMap(resp["data"])
			total := getInt(data, "total_balance")
			bonus := getInt(data, "total_bonus")
			purchased := getInt(data, "total_purchased")
			out.TotalCredits = strconv.Itoa(total)
			out.PackageName = "WPS 灵犀"
			groupEarliest := earliest
			for _, item := range asArray(data["bonus_credits"]) {
				b := asMap(item)
				if b == nil {
					continue
				}
				e := strings.Replace(getStr(b, "expire_time"), "T", " ", 1)
				if i := strings.Index(e, "+08:00"); i > 0 {
					e = e[:i]
				}
				if getInt(b, "balance") > 0 && e != "" && (groupEarliest == "" || e < groupEarliest) {
					groupEarliest = e
				}
			}
			if bonus > 0 {
				summary := asMap(data["bonus_summary"])
				totalBonus := bonus + getInt(summary, "total_consumed")
				if totalBonus < bonus {
					totalBonus = bonus
				}
				out.Overview = append(out.Overview, CreditGroup{
					Name: "赠送智点", Remaining: strconv.Itoa(bonus),
					Total:      strconv.Itoa(totalBonus),
					Used:       cdNumber(numberOf(summary["total_consumed"])),
					ExpireTime: groupEarliest,
				})
			}
			if purchased > 0 {
				out.Overview = append(out.Overview, CreditGroup{
					Name: "购买智点", Remaining: strconv.Itoa(purchased), Total: strconv.Itoa(purchased),
				})
			}
			if len(out.Overview) == 0 {
				out.Overview = append(out.Overview, CreditGroup{
					Name: "可用智点", Remaining: strconv.Itoa(total), Total: strconv.Itoa(total), ExpireTime: groupEarliest,
				})
			}
		}
	}
	out.Available = len(out.Entries) > 0 || out.TotalCredits != ""
	return out
}

// ---------------------------------------------------------------- 商汤小浣熊

// fetchRaccoonCreditDetails 映射 /points/v2/bills 的流水。
// 实测字段：event_name、biz_type、points、created_at、expire_at。
func fetchRaccoonCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: RaccoonProductName, Source: "小浣熊积分流水"}
	cookie := auth.Extra["raccoon_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		out.Error = "未找到小浣熊登录态"
		return out
	}
	h := raccoonHeaders(cookie)
	var earliest string
	_, raw, err := DoRequest(ctx, "GET", raccoonBase+
		"/api/web/points/v2/bills?paging.limit=100&type=all", h, nil, 2)
	if err != nil {
		out.Error = "流水查询失败：" + err.Error()
	} else {
		var resp map[string]any
		if json.Unmarshal(raw, &resp) != nil {
			out.Error = "流水响应解析失败"
		} else {
			data := raccoonData(resp)
			for _, item := range asArray(data["items"]) {
				b := asMap(item)
				if b == nil {
					continue
				}
				points := numberOf(b["points"])
				kind := "expense"
				if points > 0 {
					kind = "income"
				} else {
					points = -points
				}
				ts := strings.Replace(getStr(b, "created_at"), "T", " ", 1)
				if i := strings.Index(ts, "+08:00"); i > 0 {
					ts = ts[:i]
				}
				expire := strings.Replace(getStr(b, "expire_at"), "T", " ", 1)
				if i := strings.Index(expire, "+08:00"); i > 0 {
					expire = expire[:i]
				}
				if kind == "income" && expire != "" && (earliest == "" || expire < earliest) {
					earliest = expire
				}
				out.Entries = append(out.Entries, cdEntry(getStr(b, "bill_id"), ts,
					getStr(b, "event_name"), cdNumber(points), kind, "",
					getStr(b, "biz_type"), expire))
			}
		}
	}
	cdSortEntries(out.Entries)
	if earliest != "" {
		cdSaveEarliestExpiry(out.Product, earliest, "小浣熊每日赠送积分（bills.expire_at）")
	}
	_, balRaw, balErr := DoRequest(ctx, "GET", raccoonBase+"/api/web/points/v1/balance", h, nil, 2)
	if balErr == nil {
		var resp map[string]any
		if json.Unmarshal(balRaw, &resp) == nil {
			data := raccoonData(resp)
			avail := getInt(data, "available_points")
			out.TotalCredits = strconv.Itoa(avail)
			out.PackageName = "商汤小浣熊"
			if daily := getInt(data, "daily_points"); daily > 0 {
				out.Overview = append(out.Overview, CreditGroup{
					Name: "每日额度", Remaining: strconv.Itoa(daily), Total: strconv.Itoa(daily), ExpireTime: earliest,
				})
			}
			if reward := getInt(data, "reward_points"); reward > 0 {
				out.Overview = append(out.Overview, CreditGroup{
					Name: "奖励积分", Remaining: strconv.Itoa(reward), Total: strconv.Itoa(reward),
				})
			}
			if len(out.Overview) == 0 {
				out.Overview = append(out.Overview, CreditGroup{
					Name: "可用积分", Remaining: strconv.Itoa(avail), Total: strconv.Itoa(avail), ExpireTime: earliest,
				})
			}
		}
	}
	out.Available = len(out.Entries) > 0 || out.TotalCredits != ""
	return out
}

// ---------------------------------------------------------------- 华为码道

// fetchHuaweiCreditDetails 映射套餐概览与每日签到活动状态。
// 活动接口只返回「当前状态」，不是历史流水，所以只展示 USER_LOGIN 一项并明确标注。
func fetchHuaweiCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: HuaweiProductName, Source: "华为码道积分概览 + 活动状态"}
	cookie := auth.Extra["huawei_cookie"]
	if strings.TrimSpace(cookie) == "" {
		cookie = auth.Token
	}
	if strings.TrimSpace(cookie) == "" {
		out.Error = "未找到华为码道登录态"
		return out
	}
	h := huaweiHeaders(cookie)
	_, raw, err := DoRequest(ctx, "GET", huaweiOrigin+huaweiOverviewPath, h, nil, 2)
	if err != nil {
		out.Error = "积分概览查询失败：" + err.Error()
		return out
	}
	resp, err := huaweiDecode(nil, raw)
	if err != nil || resp == nil {
		out.Error = "积分概览解析失败"
		return out
	}
	data := resp
	if d := asMap(resp["data"]); d != nil {
		data = d
	}
	allPkg := asMap(data["all_credit_package"])
	basePkg := asMap(data["basic_package"])
	bonusPkg := asMap(data["bonus_credit_package"])
	remain := numberOf(allPkg["package_credit_remain"])
	out.TotalCredits = cdNumber(remain)
	out.PackageName = "华为码道"
	if expiring := numberOf(allPkg["expiring_credit_amount"]); expiring > 0 {
		out.SharedNote = fmt.Sprintf("%s 积分即将到期（当日有效）", cdNumber(expiring))
	}
	if b := numberOf(basePkg["package_credit_remain"]); b > 0 {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "基础套餐积分", Remaining: cdNumber(b), Total: cdNumber(numberOf(basePkg["package_credit_amount"])),
			Used: cdNumber(numberOf(basePkg["package_credit_used"])),
		})
	}
	if b := numberOf(bonusPkg["package_credit_remain"]); b > 0 {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "奖励积分", Remaining: cdNumber(b), Total: cdNumber(numberOf(bonusPkg["package_credit_amount"])),
			Used: cdNumber(numberOf(bonusPkg["package_credit_used"])),
		})
	}
	if len(out.Overview) == 0 {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "可用积分", Remaining: out.TotalCredits, Total: out.TotalCredits,
		})
	}
	// 活动状态：只展示每日签到，避免把学生/注册等一次性活动当成当天流水。
	camp, cerr := (&HuaweiAdapter{name: HuaweiProductName}).queryDailyCampaign(ctx, cookie)
	if cerr == nil && camp.CampaignID != "" && huaweiStatusDone(camp.Status) {
		out.Entries = append(out.Entries, cdEntry(camp.CampaignID,
			time.Now().Format("2006-01-02")+" 00:00:00", campTitle(camp),
			cdNumber(camp.Amount), "income", "", "活动当前状态（非完整历史）："+camp.Status, ""))
	}
	out.Available = out.TotalCredits != ""
	return out
}

// campTitle 返回每日签到活动的展示标题。
func campTitle(c huaweiCampaign) string {
	if c.Amount > 0 {
		return fmt.Sprintf("每日签到领%d积分", c.Amount)
	}
	return "每日签到领积分"
}
