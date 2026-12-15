package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/credential"
	"auto-checkin/internal/datadir"
)

// CreditInfo 是一个产品的账户积分快照，供界面展示。
// Total 为账户积分余额（WorkBuddy 读资源汇总接口的 TotalCredits；智谱读积分余额）；
// Today 为今日签到所得；Streak 为连续签到天数；Plan 为套餐名（如"体验版"）。
type CreditInfo struct {
	Total  string `json:"total,omitempty"`
	Today  string `json:"today,omitempty"`
	Streak int    `json:"streak,omitempty"`
	Plan   string `json:"plan,omitempty"`
}

// CreditState 是按产品名索引的积分快照，落盘缓存。
// 界面只读缓存，不额外打接口；签到/巡检成功后由 RefreshCredits 更新。
type CreditState struct {
	Products  map[string]CreditInfo `json:"products"`
	UpdatedAt string                `json:"updatedAt,omitempty"`
}

var (
	creditMu    sync.RWMutex
	creditCache *CreditState
)

// creditsStatePath 是积分快照的缓存文件。
func creditsStatePath() string {
	return datadir.Path("credits_state.json")
}

// LoadCredits 读取积分快照缓存（没有则返回空快照）。
func LoadCredits() *CreditState {
	creditMu.RLock()
	if creditCache != nil {
		out := *creditCache
		creditMu.RUnlock()
		return &out
	}
	creditMu.RUnlock()

	data, err := os.ReadFile(creditsStatePath())
	if err != nil {
		return &CreditState{Products: map[string]CreditInfo{}}
	}
	var s CreditState
	if err := json.Unmarshal(data, &s); err != nil || s.Products == nil {
		return &CreditState{Products: map[string]CreditInfo{}}
	}
	creditMu.Lock()
	creditCache = &s
	creditMu.Unlock()
	return &s
}

// saveCredits 把积分快照写入缓存文件与内存。
func saveCredits(s *CreditState) {
	if s.Products == nil {
		s.Products = map[string]CreditInfo{}
	}
	s.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	data, err := json.MarshalIndent(s, "", "  ")
	if err == nil {
		_ = os.WriteFile(creditsStatePath(), data, 0600)
	}
	creditMu.Lock()
	copy := *s
	creditCache = &copy
	creditMu.Unlock()
}

// RefreshCredits 抓取各产品的账户积分并更新缓存。
// 只做必要的只读请求；某个产品失败不影响其它产品，也不覆盖其旧值。
// 在签到/成长巡检之后调用，避免界面刷新时额外打接口（智谱有频控）。
func RefreshCredits(ctx context.Context) *CreditState {
	state := LoadCredits()
	if state.Products == nil {
		state.Products = map[string]CreditInfo{}
	}
	prov := &credential.MultiProvider{CookieDir: "cookies"}

	for _, a := range adapter.All() {
		switch a.Name() {
		case growthProduct:
			if info, ok := fetchWorkBuddyCredits(ctx, prov, a); ok {
				state.Products[growthProduct] = info
			}
		case "智谱清言":
			if info, ok := fetchZhipuCredits(ctx, prov, a); ok {
				state.Products["智谱清言"] = info
			}
		case adapter.TraeProductName:
			if info, ok := fetchTraeCredits(ctx, prov, a); ok {
				state.Products[adapter.TraeProductName] = info
			}
		case "Qoder CN":
			if info, ok := fetchQoderWebCredits(ctx); ok {
				state.Products["Qoder CN"] = info
			}
		case adapter.MeooProductName:
			if info, ok := fetchMeooCredits(ctx); ok {
				state.Products[adapter.MeooProductName] = info
			}
		case minimaxProductName:
			if info, ok := fetchMiniMaxCredits(ctx, prov, a); ok {
				state.Products[minimaxProductName] = info
			}
		case adapter.LingxiProductName:
			// 灵犀/魔搭/小浣熊的积分在签到快照里更新，这里读缓存。
			if info, ok := fetchSimpleCredit(a.Name()); ok {
				state.Products[a.Name()] = info
			}
		case adapter.RaccoonProductName, adapter.ModelScopeProductName,
			adapter.DoubaoProductName, adapter.TeleAgentProductName:
			if info, ok := fetchSimpleCredit(a.Name()); ok {
				state.Products[a.Name()] = info
			}
		}
	}
	saveCredits(state)
	return state
}

// fetchQoderWebCredits 从 Qoder web 用量接口读取积分（需用户先完成 web 登录）。
// 没有登录态时返回 false，保留旧缓存值，不影响其它产品。
func fetchQoderWebCredits(ctx context.Context) (CreditInfo, bool) {
	if !adapter.HasQoderWebSession() {
		return CreditInfo{}, false
	}
	credits, err := adapter.QueryQoderWebCredits(ctx)
	if err != nil || credits.Total == "" {
		return CreditInfo{}, false
	}
	// 副信息展示额度：剩余/总额（今日签到所得由活动接口单独展示，这里不混用）。
	return CreditInfo{
		Total: credits.Total,
		Plan:  credits.Plan,
	}, true
}

// minimaxProductName 是 MiniMax Code 的产品展示名，与适配器保持一致。
const minimaxProductName = "MiniMax Code"

// fetchMiniMaxCredits 读取 MiniMax Code 的积分余额与今日所得。
//
// 数据来自客户端「用量」页同一个接口 /credit/details：
// 余额 = 未过期明细的剩余积分之和。连签天数由 signin/status 面板补上，
// 面板失败不影响余额展示。
func fetchMiniMaxCredits(ctx context.Context, prov *credential.MultiProvider, a adapter.Adapter) (CreditInfo, bool) {
	auth, err := prov.Resolve(ctx, a)
	if err != nil || auth.Token == "" {
		return CreditInfo{}, false
	}
	info, err := adapter.QueryMiniMaxCredits(ctx, auth.Extra["minimax_uid"], auth.Token)
	if err != nil {
		return CreditInfo{}, false
	}
	// 明细里的 expire_at_ms 是每笔积分的权威到期时间，优先于按签到日推算。
	if info.ExpireAtMs > 0 {
		adapter.SaveCreditExpiry(minimaxProductName,
			time.UnixMilli(info.ExpireAtMs).Format("2006-01-02 15:04"),
			"签到积分到账后 30 天（平台明细精确到期）")
	}
	// 明细里的签到记录是平台侧的权威事实：用它补齐「应用没运行 / 还没对接」
	// 而漏掉的签到日（例如用户在客户端手动签的那几天）。
	RecordSigninRecords(a.Name(), info.Signins)
	if info.Total == "" && info.Today == "" {
		return CreditInfo{}, false
	}
	return CreditInfo{
		Total:  info.Total,
		Today:  info.Today,
		Streak: info.Streak,
	}, true
}

// fetchMeooCredits 读取秒悟积分：有 web 登录态时实时查余额并回写快照，
// 否则退回上次落盘的快照（离线也能展示）。
func fetchMeooCredits(ctx context.Context) (CreditInfo, bool) {
	if adapter.HasMeooWebSession() {
		if sess, err := adapter.LoadMeooWebSession(); err == nil {
			balance, plan, quota, ierr := adapter.QueryMeooEntitlementInfo(ctx, sess.Cookie)
			if ierr == nil && balance != "" {
				// 实时值优先；今日积分沿用快照（当天有效），并补上额度兜底。
				st, _ := adapter.LoadMeooCreditState()
				today := st.Today
				if st.Date != time.Now().Format("2006-01-02") {
					today = ""
				}
				if today == "" && quota > 0 {
					today = fmt.Sprintf("%d", quota)
				}
				_ = adapter.SaveMeooCreditState(adapter.MeooCreditState{
					Total: balance, Plan: plan, Today: today,
					Date: time.Now().Format("2006-01-02"),
				})
				return CreditInfo{Total: balance, Today: today, Plan: plan}, true
			}
		}
	}
	st, err := adapter.LoadMeooCreditState()
	if err != nil || st.Total == "" {
		return CreditInfo{}, false
	}
	// 今日积分只显示当天发放的，跨天自动失效。
	today := st.Today
	if st.Date != time.Now().Format("2006-01-02") {
		today = ""
	}
	return CreditInfo{Total: st.Total, Today: today, Plan: st.Plan}, true
}

// fetchTraeCredits 读取 Trae CN 账户积分余额与套餐名。
// 网页登录走 web_user_ent_usage，桌面端沿用 ide_user_ent_usage。
func fetchTraeCredits(ctx context.Context, prov *credential.MultiProvider, a adapter.Adapter) (CreditInfo, bool) {
	auth, err := prov.Resolve(ctx, a)
	if err != nil || auth.Token == "" {
		return CreditInfo{}, false
	}
	bal, err := adapter.QueryTraeBalanceForAuth(ctx, auth)
	if err != nil {
		return CreditInfo{}, false
	}
	if bal.Total <= 0 {
		return CreditInfo{}, false
	}
	return CreditInfo{
		Total: formatCreditBalance(bal.Total),
		Plan:  bal.Plan,
	}, true
}

// fetchWorkBuddyCredits 读取账户积分余额与签到信息。
//
// 注意口径：账户"积分余额"来自资源汇总接口 /billing/meter/get-user-resource-summary
// 的 TotalCredits（如 8265.6），与签到活动的 total_credits（签到累计积分，如 1000）
// 是两个不同字段。界面展示的"账户积分"必须是前者，否则数值对不上客户端账户页。
// 签到状态接口这里只用来取今日所得与连签天数。
func fetchWorkBuddyCredits(ctx context.Context, prov *credential.MultiProvider, a adapter.Adapter) (CreditInfo, bool) {
	auth, err := prov.Resolve(ctx, a)
	if err != nil || auth.Token == "" {
		return CreditInfo{}, false
	}
	headers := adapter.WorkBuddyHeaders(auth.Token, auth.Extra)
	endpoint := adapter.WorkBuddyEndpoint(auth.Extra)

	// 1) 账户积分余额（资源汇总）——这是界面"账户积分"的主值。
	info := CreditInfo{}
	var summary map[string]any
	if _, body, e := adapter.DoRequest(ctx, "POST",
		endpoint+"/billing/meter/get-user-resource-summary", headers, nil, 3); e == nil {
		if json.Unmarshal(body, &summary) == nil {
			info.Total = formatCreditBalance(adapter.Dig(summary, "TotalCredits"))
			info.Plan = strVal(adapter.Dig(summary, "SubscriptionPackageName"))
		}
	}

	// 2) 签到信息：今日所得 + 连签天数。
	_, body, err := adapter.DoRequest(ctx, "POST",
		endpoint+"/v2/billing/meter/checkin-activity-status", headers, nil, 3)
	if err == nil {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			info.Streak = appAsInt(adapter.Dig(m, "streak_days"))
			if today := adapter.Dig(m, "today_credit"); today != nil {
				info.Today = creditNum(today)
			}
		}
	}

	if info.Total == "" && info.Today == "" {
		return CreditInfo{}, false
	}
	return info, true
}

// formatCreditBalance 把账户余额格式化为客户端展示样式：
// 去掉浮点误差尾巴（8265.60000088 -> 8265.6），整数不带小数点（1000 -> 1000）。
func formatCreditBalance(v any) string {
	if v == nil {
		return ""
	}
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case json.Number:
		f, _ = x.Float64()
	case string:
		f, _ = strconv.ParseFloat(strings.TrimSpace(x), 64)
	default:
		return ""
	}
	if f <= 0 {
		return strconv.FormatInt(int64(f), 10)
	}
	// 四舍五入到 2 位小数以消除浮点误差，再用 -1 精度输出最短表示。
	f = math.Round(f*100) / 100
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// strVal 把任意值转成字符串（仅接受 string）。
func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// fetchZhipuCredits 从 member_info 读取积分余额。
func fetchZhipuCredits(ctx context.Context, prov *credential.MultiProvider, a adapter.Adapter) (CreditInfo, bool) {
	auth, err := prov.Resolve(ctx, a)
	if err != nil || auth.Token == "" {
		return CreditInfo{}, false
	}
	info, err := adapter.FetchMemberInfo(ctx, auth.Token)
	if err != nil {
		return CreditInfo{}, false
	}
	// 顺带刷新本地 profile 缓存，账号信息也能拿到积分余额。
	_ = adapter.SaveZhipuProfile(info)
	return CreditInfo{Total: info.Balance}, info.Balance != ""
}

// creditNum 把积分数值转成展示字符串（整数不带小数点）。
func creditNum(v any) string {
	switch x := v.(type) {
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', 2, 64)
	case json.Number:
		return x.String()
	case string:
		return x
	default:
		return ""
	}
}

// appAsInt 把 JSON 数值转成 int（非数值返回 0）。
func appAsInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case int:
		return x
	default:
		return 0
	}
}
