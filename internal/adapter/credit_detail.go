package adapter

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"auto-checkin/internal/datadir"
)

// CreditDetailEntry 是积分明细里的一笔记录（收入或消耗）。
//
// 刻意不保存平台返回的 input 原文：那是对话提示词，属于用户隐私，
// 界面只需要一句截断摘要（inputTrunc）。
type CreditDetailEntry struct {
	ID        string `json:"id,omitempty"`
	Time      string `json:"time,omitempty"`
	Title     string `json:"title,omitempty"`
	Amount    string `json:"amount,omitempty"`
	Model     string `json:"model,omitempty"`
	Kind      string `json:"kind"` // expense / income
	Client    string `json:"client,omitempty"`
	App       string `json:"app,omitempty"`
	Remark    string `json:"remark,omitempty"`    // 来源说明，如「来自 群聊-搜索规划师」
	ExpireAt  string `json:"expireAt,omitempty"`  // 该笔积分的到期时间（获得记录）
}

// CreditGroup 是积分概览里的一个账户分组（套餐基础 / 平台奖励 / 加量包…）。
// RefreshTime / ExpireTime 对应客户端「积分概览」里的时间标签：
//   - 套餐基础积分显示「下次刷新时间」（月度重置）
//   - 平台奖励积分显示「最近到期时间」（逐笔积分包最早到期）
type CreditGroup struct {
	Name        string `json:"name,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Remaining   string `json:"remaining,omitempty"`
	Total       string `json:"total,omitempty"`
	Used        string `json:"used,omitempty"`
	RefreshTime string `json:"refreshTime,omitempty"` // 下次刷新时间
	ExpireTime  string `json:"expireTime,omitempty"`  // 最近到期时间
	RemainPct   string `json:"remainPct,omitempty"`    // 剩余百分比，如 "92"
}

// CreditDetails 是一个平台的积分明细快照，按平台名落盘缓存。
type CreditDetails struct {
	Product       string              `json:"product"`
	Available     bool                `json:"available"`
	TotalCredits  string              `json:"totalCredits,omitempty"`  // 总剩余积分（大数字）
	PackageName   string              `json:"packageName,omitempty"`   // 套餐名，如「体验版」
	SharedNote    string              `json:"sharedNote,omitempty"`    // 共享提示，如「已加入 Buddy One，可共享 WorkBuddy 积分」
	Overview      []CreditGroup       `json:"overview,omitempty"`
	Entries       []CreditDetailEntry `json:"entries,omitempty"`
	Source        string              `json:"source,omitempty"`
	Error         string              `json:"error,omitempty"`
	UpdatedAt     string              `json:"updatedAt,omitempty"`
}

// creditDetailsPath 返回积分明细缓存路径。
func creditDetailsPath() string { return datadir.Path("credit_details.json") }

// LoadCreditDetails 读取全部平台的积分明细缓存。
func LoadCreditDetails() map[string]CreditDetails {
	out := map[string]CreditDetails{}
	data, err := os.ReadFile(creditDetailsPath())
	if err != nil {
		return out
	}
	if json.Unmarshal(data, &out) != nil || out == nil {
		return map[string]CreditDetails{}
	}
	return out
}

// SaveCreditDetails 保存某平台的积分明细快照。
func SaveCreditDetails(d CreditDetails) {
	all := LoadCreditDetails()
	d.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	all[d.Product] = d
	if data, err := json.MarshalIndent(all, "", "  "); err == nil {
		_ = os.WriteFile(creditDetailsPath(), data, 0600)
	}
}

// CleanDetailTitle 把接口里的截断摘要处理成适合展示的一句话：
// 去掉 <image_local_path> 这类占位标签，压掉换行，限制长度。
func CleanDetailTitle(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if i := strings.Index(s, "<image_local_path>"); i >= 0 {
		if j := strings.Index(s[i:], "</image_local_path>"); j >= 0 {
			s = s[:i] + "[图片]" + s[i+j+len("</image_local_path>"):]
		} else {
			s = s[:i] + "[图片]"
		}
	}
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > 80 {
		return string(runes[:80]) + "…"
	}
	return s
}
