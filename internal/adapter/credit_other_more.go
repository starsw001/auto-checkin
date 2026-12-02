package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// 本文件补齐其余平台的积分明细：这些平台只提供余额/签到状态，
// 没有公开的流水查询接口。界面会明确标注数据来源，不把推算值冒充平台流水。

// ---------------------------------------------------------------- 百度搭子 DuMate

// fetchDuMateCreditDetails 用登录奖励接口的 signInDays 还原获得记录。
// 平台每天固定 +500，签到日由服务端返回，可信；但接口不提供消费流水。
func fetchDuMateCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: dumateProduct, Source: "DuMate 每日登录积分状态"}
	cookie := auth.Extra["dumate_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		out.Error = "未找到 DuMate 登录态"
		return out
	}
	h := dumateHeaders(cookie, auth.Extra["dumate_csrf"])
	_, raw, err := DoRequest(ctx, "GET",
		"https://console.bce.baidu.com/api/dumate/points/loginBonusInfo", h, nil, 2)
	if err != nil {
		out.Error = "积分状态查询失败：" + err.Error()
		return out
	}
	var resp map[string]any
	if json.Unmarshal(raw, &resp) != nil || getInt(resp, "code") != 0 {
		out.Error = "积分状态解析失败"
		return out
	}
	result := asMap(resp["result"])
	total := getInt(result, "totalPoints")
	out.TotalCredits = strconv.Itoa(total)
	out.PackageName = "百度搭子 DuMate"
	out.SharedNote = "平台只提供每日登录积分状态，暂无消费流水接口"
	out.Overview = append(out.Overview, CreditGroup{
		Name: "累计积分", Remaining: strconv.Itoa(total), Total: strconv.Itoa(total),
	})
	for _, day := range asArray(result["signInDays"]) {
		d := stringOf(day)
		if len(d) != 10 {
			continue
		}
		out.Entries = append(out.Entries, cdEntry("", d+" 00:00:00",
			"每日登录积分", "500.00", "income", "",
			"按服务端返回的签到日还原（非消费流水）", ""))
	}
	cdSortEntries(out.Entries)
	out.Available = out.TotalCredits != ""
	return out
}

// ---------------------------------------------------------------- 秒悟 Meoo

// fetchMeooCreditDetails 映射 /entitlement/get 的权益与额度。
// 该平台没有公开的点数流水接口，所以明细页只展示概览并说明原因。
func fetchMeooCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: MeooProductName, Source: "秒悟账户权益（entitlement/get）"}
	cookie := auth.Extra["meoo_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		out.Error = "未找到秒悟登录态"
		return out
	}
	balance, plan, dailyQuota, err := QueryMeooEntitlementInfo(ctx, cookie)
	if err != nil {
		out.Error = "权益查询失败：" + err.Error()
		return out
	}
	out.TotalCredits = balance
	out.PackageName = plan
	out.SharedNote = "平台未提供积分流水查询接口，这里展示账户余额与每日额度"
	if balance == "" {
		out.Available = false
		return out
	}
	out.Overview = append(out.Overview, CreditGroup{
		Name: "可用积分", Remaining: balance, Total: balance, Kind: "balance",
	})
	if dailyQuota > 0 {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "每日登录额度", Remaining: strconv.Itoa(dailyQuota), Total: strconv.Itoa(dailyQuota),
		})
	}
	out.Available = true
	return out
}

// ---------------------------------------------------------------- Trae CN

// fetchTraeCreditDetails 映射账户余额与套餐。
// Trae 的签到状态接口不提供流水；不把本地签到历史伪装成平台明细。
func fetchTraeCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: TraeProductName, Source: "Trae 账户用量接口"}
	token := auth.Token
	if token == "" {
		out.Error = "未找到 Trae 登录态"
		return out
	}
	bal, err := QueryTraeBalanceForAuth(ctx, auth)
	if err != nil {
		out.Error = "积分余额查询失败：" + err.Error()
		return out
	}
	total := strconv.FormatFloat(bal.Total, 'f', 2, 64)
	out.TotalCredits = total
	out.PackageName = bal.Plan
	out.SharedNote = "平台未提供积分流水查询接口，这里展示账户余额"
	out.Overview = append(out.Overview, CreditGroup{
		Name: "账户积分", Remaining: total, Total: total, Kind: "balance",
	})
	out.Available = bal.Total > 0
	return out
}

// ---------------------------------------------------------------- Qoder CN

// fetchQoderCreditDetails 优先用 Web 用量页会话读真实额度；
// 没有 Web 会话时退回桌面端活动列表，明确标注只有活动状态、没有余额。
func fetchQoderCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: "Qoder CN", Source: "Qoder 用量页 / 桌面端活动"}
	if credits, err := QueryQoderWebCredits(ctx); err == nil && credits.Total != "" {
		out.TotalCredits = credits.Total
		out.PackageName = credits.Plan
		out.Overview = append(out.Overview, CreditGroup{
			Name: "个人资源包", Remaining: credits.Total, Total: credits.Limit,
			Used: credits.Used, Kind: "quota",
		})
		if credits.Limit != "" {
			used, _ := strconv.ParseFloat(credits.Used, 64)
			limit, _ := strconv.ParseFloat(credits.Limit, 64)
			if limit > 0 {
				out.Overview[0].RemainPct = strconv.FormatFloat((limit-used)/limit*100, 'f', 0, 64)
			}
		}
		out.Available = true
		return out
	}

	// 桌面端活动列表：只展示「已领取」的发币活动，注明不是完整流水。
	token := auth.Token
	if token == "" {
		out.Error = "未找到 Qoder 登录态（余额需重新登录 Web 用量页）"
		return out
	}
	_, raw, err := DoRequest(ctx, "GET", "https://openapi.qoder.com.cn/sash/api/v1/me/campaigns",
		qoderHeaders(token, auth.Extra), nil, 2)
	if err != nil {
		out.Error = "活动查询失败：" + err.Error()
		return out
	}
	var resp map[string]any
	if json.Unmarshal(raw, &resp) != nil {
		out.Error = "活动响应解析失败"
		return out
	}
	var campaigns []any
	if d := asMap(resp["data"]); d != nil {
		campaigns = asArray(d["campaigns"])
	}
	if len(campaigns) == 0 {
		campaigns = asArray(Dig(resp, "campaigns"))
	}
	for _, item := range campaigns {
		c := asMap(item)
		if c == nil {
			continue
		}
		status := strings.ToUpper(stringOf(c["status"]))
		if status != "CLAIMED" && status != "CONFIRMED" && status != "RECEIVED" {
			continue
		}
		amount := numberOf(c["amount"])
		if amount <= 0 {
			amount = numberOf(c["benefitAmount"])
		}
		out.Entries = append(out.Entries, cdEntry(fmt.Sprintf("%v", c["campaignId"]),
			"", stringOf(c["title"]), cdNumber(amount), "income", "",
			"桌面端活动状态（非完整流水）", ""))
	}
	out.SharedNote = "Web 用量页登录态缺失，余额暂不可用；下方仅展示桌面端活动状态"
	out.Available = len(out.Entries) > 0
	return out
}

// ---------------------------------------------------------------- 讯飞星辰 AStudio

// fetchAStudioCreditDetails 映射 points/balance，并尝试读取积分流水。
// 流水接口在不同客户端版本间路径不稳定，读不到就只展示余额并说明。
func fetchAStudioCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: astudioProduct, Source: "星辰账户积分接口"}
	if auth.Token == "" {
		out.Error = "未找到星辰登录态"
		return out
	}
	// 网页登录与桌面端共用 points/* 接口，仅身份头不同。
	h := astudioHeadersForAuth(auth)
	bal, err := astudioRequest(ctx, "points/balance", "GET", "", h)
	if err != nil {
		out.Error = "积分余额查询失败：" + err.Error()
		return out
	}
	data := asMap(bal["data"])
	total := numberOf(data["totalBalance"])
	activity := numberOf(data["activityBalance"])
	out.TotalCredits = cdNumber(total)
	out.PackageName = "讯飞星辰 AStudio"
	out.SharedNote = "平台未提供稳定的流水查询接口，这里展示账户余额"
	if total > 0 {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "账户积分", Remaining: cdNumber(total), Total: cdNumber(total), Kind: "balance",
		})
	}
	// 客户端的 totalBalance 有时与 activityBalance 相同（都是活动池余额），
	// 相等时不重复展示两张卡片。
	if activity > 0 && activity != total {
		out.Overview = append(out.Overview, CreditGroup{
			Name: "活动积分", Remaining: cdNumber(activity), Total: cdNumber(activity),
		})
	}
	// 流水接口存在时按通用字段映射；不存在时保持 entries 为空。
	for _, path := range []string{"points/records", "points/record/list"} {
		rawResp, err := astudioRequest(ctx, path, "GET", "", h)
		if err != nil || !getBool(rawResp, "flag") {
			continue
		}
		records := asArray(asMap(rawResp["data"])["records"])
		if len(records) == 0 {
			records = asArray(asMap(rawResp["data"])["list"])
		}
		for _, item := range records {
			r := asMap(item)
			if r == nil {
				continue
			}
			amount := numberOf(r["amount"])
			kind := "expense"
			if amount > 0 {
				kind = "income"
			} else {
				amount = -amount
			}
			ts := getStr(r, "createTime")
			if ts == "" {
				ts = getStr(r, "gmtCreated")
			}
			out.Entries = append(out.Entries, cdEntry(getStr(r, "id"), ts,
				getStr(r, "title"), cdNumber(amount), kind, "",
				getStr(r, "description"), getStr(r, "expireTime")))
		}
		if len(records) > 0 {
			break
		}
	}
	cdSortEntries(out.Entries)
	out.Available = len(out.Overview) > 0 || len(out.Entries) > 0
	return out
}
