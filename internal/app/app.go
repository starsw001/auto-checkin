// Package app holds the shared check-in orchestration used by both the CLI and
// the system-tray GUI, so behavior stays identical across entry points.
package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/config"
	"auto-checkin/internal/credential"
	"auto-checkin/internal/datadir"
	"auto-checkin/internal/engine"
	"auto-checkin/internal/notify"
)

// LoadConfig loads configuration, falling back to defaults on error or a missing
// file. It also sanitizes schedule/budget values so callers can rely on them.
func LoadConfig() *config.Config {
	cfg, err := config.Load()
	if err != nil {
		cfg = config.Default()
	}
	if cfg.ScheduleHour < 0 || cfg.ScheduleHour > 23 {
		cfg.ScheduleHour = 9
	}
	if cfg.ScheduleMinute < 0 || cfg.ScheduleMinute > 59 {
		cfg.ScheduleMinute = 0
	}
	if cfg.BudgetSeconds <= 0 {
		cfg.BudgetSeconds = 300
	}
	if cfg.LogPath == "" {
		cfg.LogPath = "checkin.log"
	}
	// A relative log path is resolved against the per-user data directory so a
	// double-clicked GUI app (whose working directory is arbitrary) still logs
	// to a predictable place.
	if !filepath.IsAbs(cfg.LogPath) {
		cfg.LogPath = filepath.Join(datadir.Dir(), cfg.LogPath)
	}
	return cfg
}

// RunCheckin performs a single check-in pass for all enabled products and
// returns the per-product results. Network failures are captured in the
// returned results rather than as an error, so the caller can still summarize.
//
// For WorkBuddy/CodeBuddy the growth center (领礼物/领任务/补登/兑换/抽奖…)
// runs right after the check-in, the same way the reference implementation
// chains them; its outcome is folded into the product's message.
func RunCheckin(ctx context.Context, cfg *config.Config) ([]adapter.Result, error) {
	log, err := notify.New(cfg.LogPath)
	if err != nil {
		return nil, err
	}
	defer log.Close()

	prov := &credential.MultiProvider{CookieDir: "cookies"}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.BudgetSeconds)*time.Second)
	defer cancel()
	results := engine.Run(cctx, adapter.All(), prov, cfg.Enabled, log)

	// 签到成功后顺带跑一轮成长中心；它出问题不能吞掉「签到已成功」这个事实。
	for i := range results {
		if results[i].Product != growthProduct {
			continue
		}
		if results[i].Status == adapter.StatusError || results[i].Status == adapter.StatusSkipped {
			continue
		}
		state, gerr := RunGrowth(cctx)
		if gerr != nil {
			results[i].Message += "；成长中心异常：" + gerr.Error()
			continue
		}
		if s := state.GrowthSummary(); s != "" {
			results[i].Message += "；" + s
		}
	}

	// 签到/成长中心跑完后刷新账户积分快照，界面展示只读缓存、不额外打接口。
	// 失败不影响签到结果：RefreshCredits 内部逐个吞掉单产品错误。
	RefreshCredits(cctx)

	// 落盘签到历史（每个平台只留最近 7 天，完整历史仍在 checkin.log 里）。
	// 放在这里而不是各个入口，是为了让定时 / 启动自动 / 手动补做都留下记录。
	RecordCheckinHistory(results)
	return results, nil
}

// RunCheckinOne 只跑指定产品的签到，用于「刚完成网页登录就立刻领取」。
//
// 与 RunCheckin 的区别：不跑成长中心、不影响其他平台，返回单个结果。
// 用户手动登录后调用它，能立即拿到当日积分，而不必等到下一次定时任务。
func RunCheckinOne(ctx context.Context, cfg *config.Config, product string) (adapter.Result, error) {
	return RunCheckinOneOpts(ctx, cfg, product, true)
}

// RunCheckinOneOpts 与 RunCheckinOne 相同，recordHistory 控制是否写入签到历史。
//
// 静默重试（每 10 分钟一次）不应污染「签到记录」，只有最终结果才落历史。
func RunCheckinOneOpts(ctx context.Context, cfg *config.Config, product string, recordHistory bool) (adapter.Result, error) {
	target := strings.TrimSpace(product)
	var one []adapter.Adapter
	for _, a := range adapter.All() {
		if a.Name() == target {
			one = append(one, a)
			break
		}
	}
	if len(one) == 0 {
		return adapter.Result{}, fmt.Errorf("未知产品: %s", product)
	}

	log, err := notify.New(cfg.LogPath)
	if err != nil {
		return adapter.Result{}, err
	}
	defer log.Close()

	prov := &credential.MultiProvider{CookieDir: "cookies"}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.BudgetSeconds)*time.Second)
	defer cancel()

	results := engine.Run(cctx, one, prov, cfg.Enabled, log)
	if len(results) == 0 {
		return adapter.Result{Product: target, Status: adapter.StatusSkipped, Message: "未执行"}, nil
	}
	RefreshCredits(cctx)
	if recordHistory {
		RecordCheckinHistory(results)
	}
	return results[0], nil
}

// DoctorRow describes one product's local credential state (no network).
type DoctorRow struct {
	Name  string
	State string
}

// AccountRow describes one product's login state and the account behind it.
type AccountRow struct {
	Product string
	State   string // 已登录 / 未登录 / 需配置
	Account adapter.AccountInfo
	Err     error
	// LoginVia 标明凭据来自哪个端（Web / 桌面端 / 浏览器 / 令牌）。
	// 界面在「已登录」徽章旁展示，方便失效时知道该去哪个端重新登录。
	LoginVia string
}

// ProductItem is one entry of the main window's product list (left column)
// together with the detail shown in the right column.
type ProductItem struct {
	Product string
	State   string
	Account adapter.AccountInfo
	Err     error
	// ActionLabel is the label of the extra button shown for this product
	// (e.g. "扫码登录" for 智谱清言); empty means no extra button.
	ActionLabel string
	// LastResult is the most recent check-in outcome for this product.
	LastResult string
}

// ProductItems inspects every product's local login state and returns the
// entries for the main window. No network calls are made.
func ProductItems() []ProductItem {
	rows := Accounts()
	items := make([]ProductItem, 0, len(rows))
	for _, r := range rows {
		item := ProductItem{
			Product: r.Product,
			State:   r.State,
			Account: r.Account,
			Err:     r.Err,
		}
		if r.State != "已登录" && r.Product == "智谱清言" {
			item.ActionLabel = "扫码登录"
		}
		items = append(items, item)
	}
	return items
}

// Detail renders the right-hand information panel of a product.
func (p ProductItem) Detail() string {
	var b strings.Builder
	b.WriteString(p.Product + "\n")
	b.WriteString(strings.Repeat("─", 44) + "\n\n")
	switch p.State {
	case "已登录":
		b.WriteString("状态：已登录\n")
	case "需配置":
		b.WriteString("状态：需要登录 / 配置\n")
	default:
		b.WriteString("状态：未登录\n")
	}
	if p.Account.LoggedIn {
		if p.Account.Name != "" {
			b.WriteString("账号：" + p.Account.Name + "\n")
		}
		if p.Account.Phone != "" {
			b.WriteString("手机：" + p.Account.Phone + "\n")
		}
		if p.Account.Email != "" {
			b.WriteString("邮箱：" + p.Account.Email + "\n")
		}
		if p.Account.UID != "" {
			b.WriteString("ID  ：" + p.Account.UID + "\n")
		}
		if !p.Account.ExpireAt.IsZero() {
			b.WriteString("有效期：" + p.Account.ExpireAt.Local().Format("2006-01-02 15:04") + "\n")
		}
		if p.Account.Note != "" {
			b.WriteString("备注：" + p.Account.Note + "\n")
		}
	} else if p.Err != nil {
		b.WriteString("\n" + firstLine(p.Err.Error(), 150) + "\n")
	} else {
		b.WriteString("\n本机未检测到该产品的登录态。\n")
	}
	if p.LastResult != "" {
		b.WriteString("\n最近一次签到\n")
		b.WriteString(strings.Repeat("─", 44) + "\n")
		b.WriteString(p.LastResult + "\n")
	}
	return b.String()
}

// firstLine returns the first line of s, truncated to maxLen characters.
func firstLine(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\r", "")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > maxLen {
		s = s[:maxLen] + "…"
	}
	return s
}

// Accounts inspects every product's local login state and reports which
// account is currently signed in. It performs no network calls.
func Accounts() []AccountRow {
	prov := &credential.MultiProvider{CookieDir: "cookies"}
	rows := make([]AccountRow, 0, len(adapter.All()))
	for _, a := range adapter.All() {
		row := AccountRow{Product: a.Name(), State: "未登录"}
		auth, err := prov.Resolve(context.Background(), a)
		switch {
		case hasQoderWebOnly(a, auth):
			// Qoder 的网页会话用于查积分，桌面令牌用于活动签到。
			// macOS 没有桌面令牌，网页登录后也必须认作已登录。
			row.State = "已登录"
			row.Account.LoggedIn = true
			row.Account.Note = "Qoder 网页登录态"
			// 账户信息在登录时缓存到本地，这里只读文件，不发网络请求。
			if u, err := adapter.LoadQoderWebUser(); err == nil {
				name := u.Name
				if name == "" {
					name = u.Username
				}
				if name == "" {
					name = "Qoder 用户"
				}
				row.Account.Name = name
				row.Account.UID = u.ID
				row.Account.Email = u.Email
				row.Account.Avatar = u.Avatar
			}
			row.LoginVia = adapter.LoginViaWeb
		case err != nil:
			row.State = "需配置"
			row.Err = err
		case auth.Empty(a.Kind()):
			row.State = "未登录"
		default:
			row.State = "已登录"
			row.Account = auth.Account
			row.Account.LoggedIn = true
		}
		// 已登录时标注来源端；未登录也标出来，方便用户知道该去哪个端登录。
		if row.LoginVia == "" {
			row.LoginVia = adapter.LoginSource(a, auth)
		}
		rows = append(rows, row)
	}
	return rows
}

// hasQoderWebOnly 判断 Qoder 是否只有网页登录态（没有桌面令牌）。
func hasQoderWebOnly(a adapter.Adapter, auth adapter.Auth) bool {
	return a.Name() == "Qoder CN" && auth.Token == "" && adapter.HasQoderWebSession()
}

// AccountText renders the account listing shown in the main window and by the
// "account" command line.
func AccountText() string {
	var b strings.Builder
	b.WriteString("当前登录账号\n")
	b.WriteString(strings.Repeat("─", 46))
	b.WriteString("\n")
	for _, r := range ProductItems() {
		b.WriteString(r.Detail())
		b.WriteString("\n")
	}
	return b.String()
}

// Doctor probes each product's local credential availability without any
// network calls, so it is safe to run repeatedly from the tray.
func Doctor() []DoctorRow {
	prov := &credential.MultiProvider{CookieDir: "cookies"}
	rows := make([]DoctorRow, 0, len(adapter.All()))
	for _, a := range adapter.All() {
		auth, err := prov.Resolve(context.Background(), a)
		state := "未找到凭据"
		if hasQoderWebOnly(a, auth) {
			state = "已找到凭据（网页）"
		} else if err != nil {
			state = "错误: " + err.Error()
		} else if !auth.Empty(a.Kind()) {
			state = "已找到凭据"
		}
		rows = append(rows, DoctorRow{Name: a.Name(), State: state})
	}
	return rows
}

// ListProducts returns the display names of all registered products.
func ListProducts() []string {
	names := make([]string, 0, len(adapter.All()))
	for _, a := range adapter.All() {
		names = append(names, a.Name())
	}
	return names
}

// Summary formats the rollup line for a check-in pass.
func Summary(results []adapter.Result) string {
	return notify.Summary(results)
}

// FormatResults renders per-product results as multi-line text for display.
func FormatResults(results []adapter.Result) string {
	var b strings.Builder
	if len(results) == 0 {
		return "(无结果)"
	}
	for _, r := range results {
		b.WriteString("- ")
		b.WriteString(r.Product)
		b.WriteString(": ")
		b.WriteString(string(r.Status))
		if r.Points > 0 {
			b.WriteString(fmt.Sprintf(" +%d", r.Points))
		}
		if r.Message != "" {
			b.WriteString(" (" + r.Message + ")")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
