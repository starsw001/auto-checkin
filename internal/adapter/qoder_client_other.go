//go:build !windows

package adapter

// QoderMachineOS 在非 Windows 平台返回空串：Qoder 桌面客户端只在 Windows 上
// 提供本地登录态，其他平台的请求头可以留空（服务端不校验该字段时仍可用）。
func QoderMachineOS() string { return "" }
