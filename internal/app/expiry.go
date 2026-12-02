package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/datadir"
)

// ExpiryRule 描述某平台积分的有效期口径。
//
// Mode 取值：
//   - days          每笔积分从到账时刻起 N 天（MiniMax / WorkBuddy / Qoder…）
//   - hours         每笔积分从到账时刻起 N 小时（ModelScope 短期魔粒）
//   - end_of_day    发放当日 23:59:59 清零（华为码道签到积分）
//   - calendar_month 发放所在自然月月底清零（部分平台的月度赠分）
//   - permanent     永久有效（商汤加油包等，通常不作为签到积分口径）
//   - unknown       尚未查到，界面提示「待确认」，等用户提供后写进规则文件
type ExpiryRule struct {
	Mode   string `json:"mode"`
	Days   int    `json:"days,omitempty"`
	Hours  int    `json:"hours,omitempty"`
	Note   string `json:"note,omitempty"`
	Source string `json:"source,omitempty"`
	// Phases 用于平台中途改规则的场景（如 WorkBuddy 自 2026-12-01 起把
	// 成长计划积分有效期从 30 天改为 7 天）。按到账日选最后一个已生效的阶段。
	Phases []ExpiryPhase `json:"phases,omitempty"`
}

// ExpiryPhase 是按到账日期生效的一段有效期口径。
type ExpiryPhase struct {
	EffectiveFrom string `json:"effectiveFrom,omitempty"` // YYYY-MM-DD，空表示一直有效
	Days          int    `json:"days,omitempty"`
	Hours         int    `json:"hours,omitempty"`
	Note          string `json:"note,omitempty"`
}

// defaultExpiryRules 是按官方规则页 / 官方社区答复整理的默认口径。
// 用户可以在 credit_expiry_rules.json 里覆盖任意平台（尤其是 unknown 的两项）。
var defaultExpiryRules = map[string]ExpiryRule{
	"WorkBuddy/CodeBuddy": {
		Mode: "days", Days: 30,
		Note:   "签到/任务积分：2026-12-01 起 7 个自然日，此前 30 天；逐笔到期以资源包接口为准",
		Source: "客户端成长计划公告 / 官方知识库",
		Phases: []ExpiryPhase{
			{Days: 30, Note: "2026-12-01 前：30 天"},
			{EffectiveFrom: "2026-12-01", Days: 7, Note: "2026-12-01 起：7 个自然日"},
		},
	},
	"智谱清言":               {Mode: "unknown", Note: "签到积分有效期待确认（免费 Token 包另有 30 天/3 个月口径）", Source: "未查到公开说明"},
	"Qoder CN":            {Mode: "days", Days: 30, Note: "每笔签到 Credits 自领取起 30 天有效", Source: "Qoder 官方活动规则"},
	"Trae CN":             {Mode: "days", Days: 31, Note: "签到积分 31 个自然日；每月登录赠分当月有效", Source: "TRAE 官方社区/套餐规则"},
	"秒悟 Meoo":             {Mode: "days", Days: 7, Note: "每日登录积分 7 天；套餐积分 1 个月；充值包 1 年", Source: "秒悟官方 FAQ"},
	"MiniMax Code":        {Mode: "days", Days: 30, Note: "签到积分到账后 30 天；明细有精确到期时间", Source: "MiniMax 官方文档"},
	"讯飞星辰 AStudio":       {Mode: "days", Days: 31, Note: "每日登录积分 31 天；新用户积分 3 个月；套餐积分按计费周期", Source: "AStudio 官方指南"},
	"百度搭子 DuMate":        {Mode: "unknown", Note: "赠送（签到）积分有效期待确认；订阅积分当期有效", Source: "未查到公开说明"},
	"魔搭 ModelScope":       {Mode: "hours", Hours: 24, Note: "短期魔粒 24 小时；长期魔粒（影响力/邀请等）90 天", Source: "魔搭魔粒体系说明"},
	"WPS 灵犀":              {Mode: "days", Days: 31, Note: "签到智点约 1 个月（31 天）；订阅按月；叠加包 372 天", Source: "灵犀官方社区/订阅协议"},
	"商汤小浣熊":              {Mode: "days", Days: 7, Note: "每日积分默认当日 24:00 清零，登录延至 7 天；流水有精确到期时间", Source: "官方积分规则/实测流水"},
	"华为码道":               {Mode: "end_of_day", Note: "每日签到积分当天有效，过期清零；升级赠送积分 30 天", Source: "华为云码道定价页"},
}

// rulesPath 返回用户可编辑的有效期规则文件路径。
func rulesPath() string { return datadir.Path("credit_expiry_rules.json") }

// LoadExpiryRules 合并默认规则与用户规则文件（用户值优先）。
// 文件不存在时按默认规则生成一份，方便用户直接改 unknown 的平台。
func LoadExpiryRules() map[string]ExpiryRule {
	out := map[string]ExpiryRule{}
	for k, v := range defaultExpiryRules {
		out[k] = v
	}
	data, err := os.ReadFile(rulesPath())
	if err != nil {
		writeDefaultRules()
		return out
	}
	// 规则文件带了一个字符串类型的 "_readme" 说明键；直接 Unmarshal 到
	// map[string]ExpiryRule 会因为值不是对象而整体失败，导致用户的所有
	// 自定义规则都被静默忽略。先解成 raw map，逐项跳过非对象条目。
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil || raw == nil {
		return out
	}
	for k, blob := range raw {
		if strings.HasPrefix(k, "_") {
			continue
		}
		var v ExpiryRule
		if json.Unmarshal(blob, &v) != nil || v.Mode == "" {
			continue
		}
		out[k] = v
	}
	return out
}

// writeDefaultRules 生成一份可编辑的规则文件。
func writeDefaultRules() {
	// 用扁平结构写：用户改起来最直观，产品名就是 key。
	flat := map[string]any{
		"_readme": "修改对应平台的 mode/days/note 即可；mode 支持 days/hours/end_of_day/calendar_month/permanent/unknown",
	}
	for k, v := range defaultExpiryRules {
		flat[k] = v
	}
	if data, err := json.MarshalIndent(flat, "", "  "); err == nil {
		_ = os.WriteFile(rulesPath(), data, 0600)
	}
}

// ProductExpiryJSON 是一个平台积分有效期的界面数据。
type ProductExpiryJSON struct {
	Product   string `json:"product"`
	Status    string `json:"status"` // active / soon / urgent / unknown / permanent / none
	ExpireAt  string `json:"expireAt,omitempty"`
	Countdown string `json:"countdown,omitempty"`
	Rule      string `json:"rule,omitempty"`
	Note      string `json:"note,omitempty"`
	Source    string `json:"source,omitempty"`
}

// ExpiryJSON 返回所有平台的有效期概览。
func ExpiryJSON() []ProductExpiryJSON {
	rules := LoadExpiryRules()
	out := make([]ProductExpiryJSON, 0, len(rules))
	for _, a := range adapter.All() {
		out = append(out, BuildProductExpiry(a.Name(), rules))
	}
	return out
}

// BuildProductExpiry 计算单个平台的有效期与倒计时。
func BuildProductExpiry(product string, rules map[string]ExpiryRule) ProductExpiryJSON {
	rule, ok := rules[product]
	if !ok {
		rule = ExpiryRule{Mode: "unknown", Note: "未配置有效期规则"}
	}
	out := ProductExpiryJSON{
		Product: product,
		Rule:    rule.Note,
		Source:  rule.Source,
	}
	switch rule.Mode {
	case "permanent":
		out.Status = "permanent"
		return out
	case "unknown":
		out.Status = "unknown"
		out.Note = "查到平台规则后，请编辑 credit_expiry_rules.json 补充"
		return out
	}

	now := time.Now()
	var exp time.Time
	source := "rule"

	// 1) 接口明确给出到期时间的优先（MiniMax / 小浣熊）。
	if snap, ok := adapter.LoadCreditExpiries()[product]; ok && snap.ExpireAt != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04", snap.ExpireAt, time.Local); err == nil && t.After(now) {
			exp, source = t, "api"
			if snap.Note != "" {
				out.Note = snap.Note
			}
		}
	}

	// 2) 当日清零 / 自然月有效：只看当前这一天/这个月的批次。
	if exp.IsZero() && rule.Mode == "end_of_day" {
		y, m, d := now.Date()
		exp = time.Date(y, m, d, 23, 59, 59, 0, now.Location())
	}
	if exp.IsZero() && rule.Mode == "calendar_month" {
		y, m, _ := now.Date()
		exp = time.Date(y, m+1, 0, 23, 59, 59, 0, now.Location())
	}

	// 3) 按签到日志里的到账时间 + 规则推算最早未过期的一笔。
	if exp.IsZero() {
		for _, grant := range grantTimesFromLog(product) {
			t := expiryForGrant(rule, grant)
			if !t.After(now) {
				continue
			}
			if exp.IsZero() || t.Before(exp) {
				exp = t
			}
		}
	}
	if exp.IsZero() {
		out.Status = "none"
		return out
	}

	out.ExpireAt = exp.Local().Format("2006-01-02 15:04")
	out.Countdown = countdownText(exp.Sub(now))
	out.Source = source
	hours := exp.Sub(now).Hours()
	if rule.Mode == "hours" {
		switch {
		case hours <= 4:
			out.Status = "urgent"
		case hours <= 12:
			out.Status = "soon"
		default:
			out.Status = "active"
		}
	} else {
		switch {
		case hours <= 24:
			out.Status = "urgent"
		case hours <= 72:
			out.Status = "soon"
		default:
			out.Status = "active"
		}
	}
	return out
}

// ruleForGrant 按到账日挑选已生效的规则阶段。
func ruleForGrant(rule ExpiryRule, grant time.Time) ExpiryRule {
	if len(rule.Phases) == 0 {
		return rule
	}
	day := grant.Format("2006-01-02")
	best := rule
	for _, p := range rule.Phases {
		if p.EffectiveFrom != "" && day < p.EffectiveFrom {
			continue
		}
		best = rule
		best.Phases = nil
		best.Days, best.Hours = p.Days, p.Hours
		if p.Note != "" {
			best.Note = p.Note
		}
	}
	return best
}

// expiryForGrant 按规则算出某笔积分的到期时间。
func expiryForGrant(rule ExpiryRule, grant time.Time) time.Time {
	rule = ruleForGrant(rule, grant)
	switch rule.Mode {
	case "days":
		return grant.AddDate(0, 0, rule.Days)
	case "hours":
		return grant.Add(time.Duration(rule.Hours) * time.Hour)
	case "end_of_day":
		y, m, d := grant.Date()
		return time.Date(y, m, d, 23, 59, 59, 0, grant.Location())
	case "calendar_month":
		y, m, _ := grant.Date()
		return time.Date(y, m+1, 0, 23, 59, 59, 0, grant.Location())
	}
	return time.Time{}
}

// countdownText 把剩余时长转成短文案。
func countdownText(d time.Duration) string {
	if d <= 0 {
		return "已过期"
	}
	hours := int(d.Hours())
	if hours >= 24 {
		days := hours / 24
		rest := hours % 24
		if rest > 0 {
			return fmt.Sprintf("剩 %d 天 %d 小时", days, rest)
		}
		return fmt.Sprintf("剩 %d 天", days)
	}
	mins := int(d.Minutes()) % 60
	if hours > 0 {
		return fmt.Sprintf("剩 %d 小时 %d 分", hours, mins)
	}
	return fmt.Sprintf("剩 %d 分钟", mins)
}

// grantTimesFromLog 从完整签到日志取某平台所有到账时间（按时间升序，每天一条）。
//
// 只保留成功/幂等/已到账的记录；早期日志可能没有 time 字段，这时用日期 09:00
// 兜底（ Minutes 精度对此场景足够）。
func grantTimesFromLog(product string) []time.Time {
	data, err := os.ReadFile(datadir.Path("checkin.log"))
	if err != nil {
		return nil
	}
	type logEntry struct {
		Product string `json:"product"`
		Status  string `json:"status"`
		Time    string `json:"time"`
	}
	byDate := map[string]time.Time{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var e logEntry
		if json.Unmarshal([]byte(line), &e) != nil || e.Product != product {
			continue
		}
		if e.Status == "error" {
			continue
		}
		var t time.Time
		if len(e.Time) >= 16 {
			if parsed, err := time.ParseInLocation("2006-01-02 15:04", e.Time[:16], time.Local); err == nil {
				t = parsed
			}
		}
		if t.IsZero() && len(e.Time) >= 10 {
			if parsed, err := time.ParseInLocation("2006-01-02", e.Time[:10], time.Local); err == nil {
				t = parsed.Add(9 * time.Hour)
			}
		}
		if t.IsZero() {
			continue
		}
		day := t.Format("2006-01-02")
		if prev, ok := byDate[day]; !ok || t.Before(prev) {
			byDate[day] = t
		}
	}
	out := make([]time.Time, 0, len(byDate))
	for _, t := range byDate {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}
