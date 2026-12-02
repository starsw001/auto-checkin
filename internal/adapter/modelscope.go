package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 魔搭 ModelScope 每日签到适配器（Web 登录，手机号/阿里云账号）。
//
// 魔搭没有独立签到按钮：调一次登录信息接口即触发当日签到（幂等）。
// 凭据是控制台创建的 ms- 访问令牌，作为 Cookie: m_session_id=<token> 使用。
// 接口（https://modelscope.cn）：
//   GET /api/v1/users/login/info          -> 触发签到并返回 NickName 等身份
//   GET /openapi/v1/magicubes/balance     -> Data.available_balance / total_balance
//   GET /openapi/v1/magicubes/transactions?page=1&page_size=50 -> 当日 EARN 流水
// 响应信封兼容 Code/Success/Data 与 code/success/data。200魔粒/天（绑阿里云+50）。

const (
	modelscopeSite        = "modelscope"
	ModelScopeProductName = "魔搭 ModelScope"
	modelscopeBase        = "https://modelscope.cn"
)

// ErrModelScopeNeedLogin 表示令牌失效。
var ErrModelScopeNeedLogin = errors.New("魔搭登录态失效，请重新登录")

// ModelScopeAdapter 实现魔搭签到。
type ModelScopeAdapter struct{ name string }

// NewModelScopeAdapter 创建魔搭签到适配器。
func NewModelScopeAdapter() *ModelScopeAdapter {
	return &ModelScopeAdapter{name: ModelScopeProductName}
}

// Name 返回产品展示名。
func (m *ModelScopeAdapter) Name() string { return m.name }

// Kind 返回凭据类型（Web Cookie）。
func (m *ModelScopeAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (m *ModelScopeAdapter) Domain() string { return "modelscope.cn" }

// modelscopeHeaders 构造请求头。
func modelscopeHeaders(cookie string) map[string]string {
	if !strings.Contains(cookie, "m_session_id=") {
		cookie = "m_session_id=" + strings.TrimSpace(cookie)
	}
	return map[string]string{
		"Cookie": cookie, "Accept": "application/json",
		"Referer":    modelscopeBase + "/",
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
}

// modelscopeDig 兼容大小写信封取 data。
func modelscopeData(m map[string]any) map[string]any {
	for _, k := range []string{"data", "Data"} {
		if d := asMap(m[k]); d != nil {
			return d
		}
	}
	return nil
}

// ResolveCred 从通用 web 会话读取魔搭令牌。
func (m *ModelScopeAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(modelscopeSite)
	if err != nil {
		return Auth{}, nil
	}
	cookie := sess.CookieForHost("modelscope.cn")
	acct := AccountInfo{LoggedIn: true, Name: "魔搭用户", Note: "魔搭 Web 登录"}
	// 取昵称与头像。
	// 注意：login/info 里 NickName 常是一串随机 ID（如 3457asdflaasdf），
	// 真正的可读昵称在 Name（如 ai666allen88），所以 Name 优先。
	if _, body, err := DoRequest(ctx, "GET", modelscopeBase+"/api/v1/users/login/info", modelscopeHeaders(cookie), nil, 1); err == nil {
		var resp map[string]any
		if json.Unmarshal(body, &resp) == nil {
			d := modelscopeData(resp)
			if name := firstNonEmpty(getStr(d, "Name"), getStr(d, "NickName"), getStr(d, "nickname")); name != "" {
				acct.Name = name
			}
			acct.Avatar = firstNonEmpty(getStr(d, "Avatar"), getStr(d, "avatar"))
			acct.Email = firstNonEmpty(getStr(d, "Email"), getStr(d, "email"))
		}
	}
	return Auth{
		Cookies: []Cookie{{Name: "m_session_id", Value: cookie, Domain: "modelscope.cn", Path: "/"}},
		Token:   cookie,
		Extra:   map[string]string{"modelscope_cookie": cookie},
		Account: acct,
	}, nil
}

// QueryModelScopeBalance 查询魔搭积分余额。
func QueryModelScopeBalance(ctx context.Context, cookie string) (total string, plan string, err error) {
	_, body, err := DoRequest(ctx, "GET", modelscopeBase+"/openapi/v1/magicubes/balance", modelscopeHeaders(cookie), nil, 2)
	if err != nil {
		return "", "", err
	}
	var resp map[string]any
	if json.Unmarshal(body, &resp) != nil {
		return "", "", errors.New("解析魔搭余额响应失败")
	}
	if getInt(resp, "Code") == 401 || getInt(resp, "code") == 401 {
		return "", "", ErrModelScopeNeedLogin
	}
	d := modelscopeData(resp)
	total = creditStr(numVal(firstNonEmpty2(d["available_balance"], d["AvailableBalance"])))
	return total, "", nil
}

// firstNonEmpty2 返回第一个非 nil 值。
func firstNonEmpty2(a, b any) any {
	if a != nil {
		return a
	}
	return b
}

// modelscopeEarn 是某一天的魔粒收入汇总。
type modelscopeEarn struct {
	// Today 是当天全部 EARN 之和（含信息完善等一次性奖励）。
	Today int
	// Daily 是当天「每日发放」类（注册并登录 / 绑定阿里云）之和。
	Daily int
	// HasDaily 表示当天已有每日发放记录，即签到已到账。
	HasDaily bool
}

// summarizeModelScopeEarn 汇总某天的魔粒收入。
//
// 字段口径（2026-11 实测）：
//
//	gmt_created   "2026-11-23"（日期字符串；不是 created_at 时间戳）
//	type          "EARN"
//	category_key  "daily"（每日发放）/ "profile"（信息完善）…
//	total_amount  魔粒数量
//
// 早期实现误用了 created_at 字段，导致「今天是否已发放」永远判为否。
func summarizeModelScopeEarn(data map[string]any, today string) modelscopeEarn {
	var out modelscopeEarn
	for _, raw := range asArray(data["records"]) {
		rec := asMap(raw)
		if rec == nil || !strings.EqualFold(getStr(rec, "type"), "EARN") {
			continue
		}
		if !strings.HasPrefix(getStr(rec, "gmt_created"), today) {
			continue
		}
		amt := getInt(rec, "total_amount")
		out.Today += amt
		if strings.EqualFold(getStr(rec, "category_key"), "daily") {
			out.Daily += amt
			out.HasDaily = true
		}
	}
	return out
}

// Checkin 触发魔搭每日签到（调 login/info 即触发）。
func (m *ModelScopeAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["modelscope_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		return Result{Product: m.name, Status: StatusSkipped, Message: "未找到魔搭登录态"}, nil
	}
	// 调 login/info 触发当日签到
	_, body, err := DoRequest(ctx, "GET", modelscopeBase+"/api/v1/users/login/info", modelscopeHeaders(cookie), nil, 2)
	if err != nil {
		return Result{Product: m.name, Status: StatusError, Message: err.Error()}, nil
	}
	var resp map[string]any
	if json.Unmarshal(body, &resp) != nil {
		return Result{Product: m.name, Status: StatusError, Message: "解析魔搭登录响应失败"}, nil
	}
	if getInt(resp, "Code") == 401 || getInt(resp, "code") == 401 {
		return Result{Product: m.name, Status: StatusError,
			Message: "魔搭登录态失效，请重新登录", NeedsAttention: true}, nil
	}
	// 查余额
	total, _, berr := QueryModelScopeBalance(ctx, cookie)

	// 查今日流水：判断每日魔粒是否已发放，并统计今日全部所得。
	today := time.Now().Format("2006-01-02")
	var earn modelscopeEarn
	if _, txBody, err := DoRequest(ctx, "GET", modelscopeBase+"/openapi/v1/magicubes/transactions?page=1&page_size=50", modelscopeHeaders(cookie), nil, 1); err == nil {
		var tx map[string]any
		if json.Unmarshal(txBody, &tx) == nil {
			earn = summarizeModelScopeEarn(modelscopeData(tx), today)
		}
	}

	var status Status
	var msg string
	switch {
	case earn.HasDaily:
		// 每日魔粒已到账（今天网页端或本轮已触发过），幂等返回已签到。
		status = StatusAlready
		if total != "" {
			msg = fmt.Sprintf("今日魔粒已到账 +%d；余额 %s 魔粒", earn.Today, total)
		} else {
			msg = fmt.Sprintf("今日魔粒已到账 +%d", earn.Today)
		}
	case berr != nil && total == "":
		// 余额和流水都拿不到，只能说明登录成功。
		status = StatusAlready
		msg = "已登录魔搭（每日登录自动发放 200 魔粒）"
	default:
		// 登录成功但今日还没有每日发放记录：可能尚未到账，如实说明而不是谎报成功。
		status = StatusSkipped
		msg = "已登录魔搭；今日魔粒尚未到账（网站规则：每日登录自动发放）"
	}
	if total != "" {
		saveSimpleCredit(m.name, total, strconv.Itoa(earn.Today), "")
	}
	return Result{Product: m.name, Status: status, Points: earn.Today, Message: msg}, nil
}

var (
	_ CredentialResolver = (*ModelScopeAdapter)(nil)
	_ Adapter            = (*ModelScopeAdapter)(nil)
)
