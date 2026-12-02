//go:build !windows

package tray

import "fmt"

// Run 在非 Windows 平台不提供原生托盘界面：桌面端由 Electron 承载界面，
// Go 侧只需要命令行能力，因此这里直接给出提示并返回。
func Run() {
	fmt.Println("原生托盘界面仅支持 Windows；请使用 Electron 桌面应用（npm start / 安装包）。")
}
