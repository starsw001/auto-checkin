//go:build !windows

package adapter

// astudioDataRootFromRegistry 非 Windows 平台不支持注册表读取。
func astudioDataRootFromRegistry() string { return "" }
