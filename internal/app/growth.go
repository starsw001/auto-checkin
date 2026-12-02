package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/credential"
	"auto-checkin/internal/datadir"
	"auto-checkin/internal/notify"
)

// GrowthState 是成长中心（WorkBuddy/CodeBuddy 活动中心）的状态快照。
//
// 它被缓存到磁盘：界面展示时直接读缓存，不会为了画界面多打接口。
type GrowthState struct {
	// Available 表示这个产品有没有成长中心。
	Available bool `json:"available"`
	// Product 是成长中心所属的产品。
	Product string `json:"product,omitempty"`
	// Report 是上一轮的一句话汇总。
	Report string `json:"report,omitempty"`
	// Credits 是上一轮获得的积分。
	Credits int `json:"credits,omitempty"`
	// Energy / StreakDays 是展示用的当前值。
	Energy     *int `json:"energy,omitempty"`
	StreakDays *int `json:"streakDays,omitempty"`
	// Steps 是上一轮各子步骤的明细。
	Steps []adapter.GrowthStep `json:"steps,omitempty"`
	// Error 是最近一次失败的原因。
	Error string `json:"error,omitempty"`
	// UpdatedAt 是快照时间。
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// growthProduct 是拥有成长中心的产品名。
const growthProduct = "WorkBuddy/CodeBuddy"

// growthStatePath 是成长中心快照的缓存文件。
func growthStatePath() string {
	return datadir.Path("growth_state.json")
}

// LoadGrowthState 读取成长中心快照（没有则返回 nil）。
func LoadGrowthState() *GrowthState {
	data, err := os.ReadFile(growthStatePath())
	if err != nil {
		return nil
	}
	var s GrowthState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	return &s
}

// SaveGrowthState 保存成长中心快照。
func SaveGrowthState(s *GrowthState) error {
	if s == nil {
		return nil
	}
	s.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path := growthStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// resolveWorkBuddyAuth 解析成长中心可用的登录态。
//
// 成长中心接口在 API 网关层要求桌面客户端的 Bearer 令牌
// （Authorization: Bearer + X-User-Id，realm="copilot"）；网页登录保存的是
// workbuddy.cn 站点 Cookie，只对签到/积分接口有效，调成长中心会被网关直接
// 401（并清空 session cookie）。因此这里必须优先使用桌面端令牌。
func resolveWorkBuddyAuth(ctx context.Context) (adapter.Auth, error) {
	// 1) 优先桌面端令牌——这是成长中心唯一稳定的鉴权方式。
	if auth, err := credential.ResolveDesktop(ctx, growthProduct); err == nil && auth.Token != "" {
		return auth, nil
	}

	// 2) 没有桌面登录态时回退网页会话，并给出可操作的说明；
	//    网页 Cookie 调成长中心必然被网关拒绝，不必发出注定失败的请求。
	prov := &credential.MultiProvider{CookieDir: "cookies"}
	for _, a := range adapter.All() {
		if a.Name() != growthProduct {
			continue
		}
		auth, err := prov.Resolve(ctx, a)
		if err != nil {
			return adapter.Auth{}, err
		}
		if auth.Extra["source"] == "website" {
			return adapter.Auth{}, fmt.Errorf("需要桌面客户端登录态（网页登录仅支持签到与积分），请登录 WorkBuddy 客户端后重试")
		}
		return auth, nil
	}
	return adapter.Auth{}, fmt.Errorf("未找到 %s 适配器", growthProduct)
}

// RunGrowth 执行一轮成长中心并更新缓存。
//
// 步骤：领旅行礼物 → 领任务/领任务奖 → 断登补登 → 连登奖励兑换 →
// 开盲盒抽奖 → 能量开 Buddy 盲盒 → 派 Buddy 出发。
func RunGrowth(ctx context.Context) (*GrowthState, error) {
	auth, err := resolveWorkBuddyAuth(ctx)
	if err != nil {
		state := &GrowthState{Available: true, Product: growthProduct, Error: err.Error()}
		_ = SaveGrowthState(state)
		logGrowth(state)
		return state, err
	}
	res, err := adapter.RunGrowth(ctx, auth)
	if err != nil {
		state := &GrowthState{Available: true, Product: growthProduct, Error: err.Error()}
		_ = SaveGrowthState(state)
		logGrowth(state)
		return state, err
	}
	state := &GrowthState{
		Available:  true,
		Product:    growthProduct,
		Report:     res.Report,
		Credits:    res.Credits,
		Energy:     res.Energy,
		StreakDays: res.StreakDays,
		Steps:      res.Steps,
	}
	_ = SaveGrowthState(state)
	logGrowth(state)
	return state, nil
}

// logGrowth 把成长中心这一轮的结果写进日志，方便在「打开日志」里回看。
func logGrowth(s *GrowthState) {
	cfg := LoadConfig()
	log, err := notify.New(cfg.LogPath)
	if err != nil {
		return
	}
	defer log.Close()
	if s == nil {
		return
	}
	if s.Error != "" {
		log.Note("成长中心异常：%s", s.Error)
		return
	}
	log.Note("成长中心：%s", s.Report)
}

// GrowthSummary 是给签到结果用的一句话摘要。
func (s *GrowthState) GrowthSummary() string {
	if s == nil {
		return ""
	}
	if s.Error != "" {
		return "成长中心：" + s.Error
	}
	if s.Report == "" {
		return ""
	}
	return "成长中心：" + s.Report
}
