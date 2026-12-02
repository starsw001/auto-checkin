package app

import (
	"encoding/json"
	"os"
	"strings"

	"auto-checkin/internal/datadir"
)

// simpleCreditFile 保存新增平台签到时抓到的积分快照（按产品名索引）。
const simpleCreditFile = "simple_credits.json"

// loadSimpleCredits 读取全部简单积分快照。
func loadSimpleCredits() map[string]CreditInfo {
	out := map[string]CreditInfo{}
	data, err := os.ReadFile(datadir.Path(simpleCreditFile))
	if err != nil {
		return out
	}
	_ = json.Unmarshal(data, &out)
	return out
}

// SaveSimpleCredit 保存单个产品的积分快照（签到成功后调用）。
func SaveSimpleCredit(product, total, today, plan string) {
	if strings.TrimSpace(product) == "" || strings.TrimSpace(total) == "" {
		return
	}
	all := loadSimpleCredits()
	all[product] = CreditInfo{Total: total, Today: today, Plan: plan}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(datadir.Path(simpleCreditFile), data, 0600)
}

// fetchSimpleCredit 读取单个产品的积分快照。
func fetchSimpleCredit(product string) (CreditInfo, bool) {
	info, ok := loadSimpleCredits()[product]
	return info, ok && info.Total != ""
}
