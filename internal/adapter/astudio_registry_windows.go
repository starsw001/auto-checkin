//go:build windows

package adapter

import (
	winreg "golang.org/x/sys/windows/registry"
)

// astudioDataRootFromRegistry 从注册表读取 AStudio 数据根目录。
// AStudio 把实际数据目录写在 HKCU\SOFTWARE\AStudioStorage 的 ProductionDataRoot。
func astudioDataRootFromRegistry() string {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `SOFTWARE\AStudioStorage`, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("ProductionDataRoot")
	if err != nil {
		return ""
	}
	return v
}
