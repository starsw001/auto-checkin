package adapter

import (
	"encoding/json"
	"os"
	"time"

	"auto-checkin/internal/datadir"
)

// CreditExpirySnapshot 是平台接口直接返回的精确到期时间。
//
// 只有接口明确给出到期字段时才写这里（目前：MiniMax 的 expire_at_ms、
// 商汤小浣熊流水里的 expire_at）。其它平台由 app 侧按规则推算，不写这个文件。
type CreditExpirySnapshot struct {
	ExpireAt  string `json:"expireAt,omitempty"` // 本地时间 "2006-01-02 15:04"
	Note      string `json:"note,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// creditExpiryPath 返回精确到期时间快照的路径。
func creditExpiryPath() string { return datadir.Path("credit_expiries.json") }

// LoadCreditExpiries 读取接口给出的精确到期时间。
func LoadCreditExpiries() map[string]CreditExpirySnapshot {
	out := map[string]CreditExpirySnapshot{}
	data, err := os.ReadFile(creditExpiryPath())
	if err != nil {
		return out
	}
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]CreditExpirySnapshot{}
	}
	return out
}

// SaveCreditExpiry 记录某平台接口返回的精确到期时间。
// expireAt 传空字符串表示清除旧值（例如登录态失效后）。
func SaveCreditExpiry(product, expireAt, note string) {
	if product == "" {
		return
	}
	all := LoadCreditExpiries()
	if expireAt == "" {
		delete(all, product)
	} else {
		all[product] = CreditExpirySnapshot{
			ExpireAt:  expireAt,
			Note:      note,
			UpdatedAt: time.Now().Format("2006-01-02 15:04:05"),
		}
	}
	if data, err := json.MarshalIndent(all, "", "  "); err == nil {
		_ = os.WriteFile(creditExpiryPath(), data, 0600)
	}
}
