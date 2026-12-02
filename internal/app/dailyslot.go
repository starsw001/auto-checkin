package app

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/datadir"
)

// 一天的签到时段名称。启动补做不占用时段标记，只有定时时段才标记，
// 避免凌晨启动时把当天标记掉、导致 09:00 不再执行。
const (
	SlotStartup = "startup"
	SlotMorning = "morning"
	SlotEvening = "evening"
)

// DailySlotState 记录「今天是否已经在定时时段签到成功」，用于晚上时段跳过。
type DailySlotState struct {
	Date string `json:"date,omitempty"` // 本地日期 2006-01-02
	Slot string `json:"slot,omitempty"` // morning / evening
	At   string `json:"at,omitempty"`   // 完成时间 yyyy-MM-dd HH:mm:ss
}

// dailySlotPath 返回当天签到标记文件路径。
func dailySlotPath() string { return datadir.Path("checkin_daily.json") }

// LoadDailySlot 读取当天签到标记；日期不是今天时视为未完成。
func LoadDailySlot() DailySlotState {
	var st DailySlotState
	data, err := os.ReadFile(dailySlotPath())
	if err != nil {
		return st
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return DailySlotState{}
	}
	if st.Date != time.Now().Format("2006-01-02") {
		return DailySlotState{}
	}
	return st
}

// MarkDailySlot 在某个定时时段签到成功后落盘标记（仅 morning/evening）。
func MarkDailySlot(slot string) {
	if slot != SlotMorning && slot != SlotEvening {
		return
	}
	st := DailySlotState{
		Date: time.Now().Format("2006-01-02"),
		Slot: slot,
		At:   time.Now().Format("2006-01-02 15:04:05"),
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(dailySlotPath(), data, 0600)
}

// ShouldSkipSlot 判断某个定时时段是否应跳过：
// 晚上时段若今天已在定时时段签到成功，则跳过；早上时段始终执行。
func ShouldSkipSlot(slot string) bool {
	if slot != SlotEvening {
		return false
	}
	st := LoadDailySlot()
	return st.Date != "" && st.Slot != ""
}

// CheckinHadSuccess 判断一轮结果里是否有产品真正签到成功或今日已签，
// 作为「当天已完成签到」的依据。
func CheckinHadSuccess(results []ResultJSON) bool {
	for _, r := range results {
		if r.Status == string(adapter.StatusSuccess) || r.Status == string(adapter.StatusAlready) {
			return true
		}
	}
	return false
}

// SlotSummary 生成定时时段的结果摘要文本。
func SlotSummary(slot string, results []ResultJSON, skipped bool) string {
	if skipped {
		return fmt.Sprintf("今日已完成签到，跳过%s时段", slotLabel(slot))
	}
	ok := 0
	fail := 0
	for _, r := range results {
		switch r.Status {
		case string(adapter.StatusSuccess), string(adapter.StatusAlready):
			ok++
		case string(adapter.StatusError):
			fail++
		}
	}
	if fail > 0 {
		// 失败的平台本轮跳过、集中提示，由用户手动签到/登录，不做自动重试。
		return fmt.Sprintf("%s时段签到：成功 %d，%d 项待手动处理", slotLabel(slot), ok, fail)
	}
	return fmt.Sprintf("%s时段签到完成：成功 %d 项", slotLabel(slot), ok)
}

// slotLabel 返回时段的中文名。
func slotLabel(slot string) string {
	switch slot {
	case SlotMorning:
		return "早上"
	case SlotEvening:
		return "晚上"
	default:
		return "定时"
	}
}
