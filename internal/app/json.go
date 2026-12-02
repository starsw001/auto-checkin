package app

import (
	"context"
	"time"

	"auto-checkin/internal/config"
)

// AccountJSON is the machine-readable account information of one product.
type AccountJSON struct {
	Name     string `json:"name,omitempty"`
	UID      string `json:"uid,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Email    string `json:"email,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Note     string `json:"note,omitempty"`
	ExpireAt string `json:"expireAt,omitempty"`
	// Credits 是账户积分快照（累计/今日/连签），来自签到时刷新的缓存。
	Credits *CreditInfo `json:"credits,omitempty"`
}

// ProductJSON is the machine-readable state of one product. It is the
// contract between the Go core and the Electron user interface.
type ProductJSON struct {
	Name     string      `json:"name"`
	State    string      `json:"state"` // 已登录 / 未登录 / 需配置
	LoggedIn bool        `json:"loggedIn"`
	Account  AccountJSON `json:"account"`
	Error    string      `json:"error,omitempty"`
	// LoginVia 是凭据来源端（Web / 桌面端 / 浏览器 / 令牌），界面在状态徽章旁展示。
	LoginVia string `json:"loginVia,omitempty"`
	// Action is the action the UI should offer, e.g. "扫码登录".
	Action string `json:"action,omitempty"`
	// Result is the most recent check-in outcome, when known.
	Result *ResultJSON `json:"result,omitempty"`
	// History 是该平台最近 7 天的签到记录（按日期倒序）。
	// 更早的记录仍在 checkin.log 里，需要回溯时用「打开日志」。
	History []HistoryEntry `json:"history,omitempty"`
	// Expiry 是积分有效期与倒计时（规则来自 credit_expiry_rules.json，
	// MiniMax / 小浣熊优先用接口给出的精确到期时间）。
	Expiry *ProductExpiryJSON `json:"expiry,omitempty"`
	// Growth carries the growth-center snapshot (WorkBuddy/CodeBuddy only).
	Growth *GrowthState `json:"growth,omitempty"`
}

// ResultJSON is the machine-readable outcome of one check-in.
type ResultJSON struct {
	Product string `json:"product"`
	Status  string `json:"status"`
	Points  int    `json:"points,omitempty"`
	// Streak 是连签天数（平台接口能提供时才有值，如 MiniMax Code）。
	Streak         int    `json:"streak,omitempty"`
	Message        string `json:"message,omitempty"`
	NeedsAttention bool   `json:"needsAttention,omitempty"`
	// Time 是本次签到的本地时间（yyyy-MM-dd HH:mm:ss），供界面展示。
	Time string `json:"time,omitempty"`
}

// ProductsJSON returns the current state of every product.
func ProductsJSON() []ProductJSON {
	rows := Accounts()
	growth := LoadGrowthState()
	credits := LoadCredits()
	history := LoadHistory()
	rules := LoadExpiryRules()
	out := make([]ProductJSON, 0, len(rows))
	for _, r := range rows {
		item := ProductJSON{
			Name:     r.Product,
			State:    r.State,
			LoggedIn: r.Account.LoggedIn,
			Account: AccountJSON{
				Name:   r.Account.Name,
				UID:    r.Account.UID,
				Phone:  r.Account.Phone,
				Email:  r.Account.Email,
				Avatar: r.Account.Avatar,
				Note:   r.Account.Note,
			},
		}
		if h, ok := history.Products[r.Product]; ok && len(h) > 0 {
			item.History = h
		}
		if !r.Account.ExpireAt.IsZero() {
			item.Account.ExpireAt = r.Account.ExpireAt.Local().Format("2006-01-02 15:04")
		}
		item.LoginVia = r.LoginVia
		if ci, ok := credits.Products[r.Product]; ok {
			c := ci
			item.Account.Credits = &c
		} else if ci, ok := fetchSimpleCredit(r.Product); ok {
			// 新增平台的积分快照（simple_credits.json，签到时写入）。
			c := ci
			item.Account.Credits = &c
		}
		if r.State == "需配置" && r.Product == "智谱清言" {
			item.Action = "扫码登录"
		}
		if r.Err != nil {
			item.Error = firstLine(r.Err.Error(), 200)
		}
		if growth != nil && growth.Product == r.Product {
			g := *growth
			item.Growth = &g
		}
		if r.Account.LoggedIn {
			e := BuildProductExpiry(r.Product, rules)
			item.Expiry = &e
		}
		out = append(out, item)
	}
	return out
}

// CheckinJSON performs a check-in pass and returns the results.
func CheckinJSON(ctx context.Context, cfg *config.Config) ([]ResultJSON, error) {
	results, err := RunCheckin(ctx, cfg)
	checkedAt := time.Now().Format("2006-01-02 15:04:05")
	out := make([]ResultJSON, 0, len(results))
	for _, r := range results {
		out = append(out, ResultJSON{
			Product:        r.Product,
			Status:         string(r.Status),
			Points:         r.Points,
			Streak:         r.Streak,
			Message:        r.Message,
			NeedsAttention: r.NeedsAttention,
			Time:           checkedAt,
		})
	}
	return out, err
}

// AttachResults merges the latest check-in results into the product list.
func AttachResults(products []ProductJSON, results []ResultJSON) []ProductJSON {
	for i := range products {
		for _, r := range results {
			if r.Product == products[i].Name {
				cp := r
				products[i].Result = &cp
			}
		}
	}
	return products
}

// Now returns the current local time (used by the UI clock).
func Now() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
