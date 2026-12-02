package config

import (
	"encoding/json"
	"os"
	"path/filepath"

	"auto-checkin/internal/datadir"
)

// ProductConfig toggles a single product.
type ProductConfig struct {
	Enabled bool `json:"enabled"`
}

// Config is the tool configuration.
type Config struct {
	Products        map[string]ProductConfig `json:"products"`
	LogPath         string                   `json:"log_path"`
	BudgetSeconds   int                      `json:"budget_seconds"`
	ScheduleEnabled bool                     `json:"schedule_enabled"`
	ScheduleHour    int                      `json:"schedule_hour"`
	ScheduleMinute  int                      `json:"schedule_minute"`
	// 一天两次签到：傍晚时段；当天若已在定时时段签到成功则自动跳过。
	ScheduleEveningEnabled bool `json:"schedule_evening_enabled"`
	ScheduleEveningHour    int  `json:"schedule_evening_hour"`
	ScheduleEveningMinute  int  `json:"schedule_evening_minute"`
	// GrowthWatchMinutes 是成长中心巡检间隔（分钟）。
	// Buddy 旅行时长在 1~4 小时之间随机，每小时扫一次就能在旅行回来后
	// 立刻领奖并继续出发，积攒旅行礼物。0 表示关闭巡检。
	GrowthWatchMinutes int `json:"growth_watch_minutes"`
}

// Default returns a sane default configuration.
func Default() *Config {
	return &Config{
		Products:               map[string]ProductConfig{},
		LogPath:                "checkin.log",
		BudgetSeconds:          300,
		ScheduleEnabled:        true,
		ScheduleHour:           8, // 早上 8:00 自动签到
		ScheduleMinute:         0,
		ScheduleEveningEnabled: true,
		ScheduleEveningHour:    17,
		ScheduleEveningMinute:  0,
		GrowthWatchMinutes:     60,
	}
}

// Path returns the config file path.
//
// Resolution order:
//  1. CHECKIN_CONFIG environment variable (explicit override);
//  2. config.json next to the executable (portable / user-editable);
//  3. <data dir>/config.json (per-user default for a double-clicked GUI app).
func Path() string {
	if p := os.Getenv("CHECKIN_CONFIG"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), "config.json")
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return filepath.Join(datadir.Dir(), "config.json")
}

// Load reads config; missing file yields defaults.
func Load() (*Config, error) {
	data, err := os.ReadFile(Path())
	if err != nil {
		if os.IsNotExist(err) {
			return Default(), nil
		}
		return nil, err
	}
	c := Default()
	if err := json.Unmarshal(data, c); err != nil {
		return nil, err
	}
	if c.Products == nil {
		c.Products = map[string]ProductConfig{}
	}
	return c, nil
}

// Enabled reports whether a product is enabled (default: enabled).
func (c *Config) Enabled(name string) bool {
	if p, ok := c.Products[name]; ok {
		return p.Enabled
	}
	return true
}

// Save writes the config back to disk.
func (c *Config) Save() error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(Path(), data, 0644)
}
