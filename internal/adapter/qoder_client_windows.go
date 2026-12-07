//go:build windows

package adapter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Qoder CN 的活动接口对「设备指纹」头很敏感：缺 Cosy-ClientType 会直接返回
// 200 但活动列表为空（"领不到"的头号原因）。这里尽量取客户端的真实值，
// 而不是编一个随机值。
//
// 指纹来源（与参考实现 qoder_signin.py 的 risk_headers 对齐）：
//   - Cosy-MachineId      ← 登录态目录下的 auth.machine-id
//   - Cosy-Version        ← 安装目录 resources/build-manifest.json 的 productVersion
//   - Cosy-MachineOS      ← 运行时架构
//   - Cosy-MachineHostname← 本机主机名
//   - Cosy-MachineToken / Cosy-MachineCode / Cosy-MachineType
//                           ← 运行 resources/umid/runtime-info.exe --account-stdin

// QoderInstallDirs 返回 Qoder CN 客户端的候选安装目录。
func QoderInstallDirs() []string {
	dirs := []string{
		`D:\Program Files\Qoder CN`,
	}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if base == "" {
			continue
		}
		if strings.Contains(base, "LOCALAPPDATA") {
			dirs = append(dirs, filepath.Join(base, "Programs", "Qoder CN"))
			continue
		}
		dirs = append(dirs, filepath.Join(base, "Qoder CN"), filepath.Join(base, "Qoder IDE"))
	}
	return dirs
}

// QoderInstallDir 返回第一个存在的安装目录（空字符串表示没找到）。
func QoderInstallDir() string {
	for _, d := range QoderInstallDirs() {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

// QoderVersion 读取客户端版本号（取不到返回空字符串）。
func QoderVersion(installDir string) string {
	if installDir == "" {
		installDir = QoderInstallDir()
	}
	if installDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(installDir, "resources", "build-manifest.json"))
	if err != nil {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	if v, ok := m["productVersion"].(string); ok {
		return v
	}
	return ""
}

// QoderMachineID 读取登录态目录里的 auth.machine-id。
func QoderMachineID(authDir string) string {
	if authDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(authDir, "auth.machine-id"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// QoderMachineOS 返回形如 "x86_64_windows" 的系统标识。
func QoderMachineOS() string {
	arch := runtime.GOARCH
	switch arch {
	case "amd64", "386":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	return arch + "_windows"
}

// QoderMachineToken 返回客户端的机器标识（machineToken/machineCode/machineType）。
//
// 它来自客户端自带的 runtime-info.exe --account-stdin（需要空 stdin）。
// 拿不到就返回空 map —— 这几个头是补充项，缺了不影响主流程。
func QoderMachineToken(installDir string) map[string]string {
	out := map[string]string{}
	if installDir == "" {
		installDir = QoderInstallDir()
	}
	if installDir == "" {
		return out
	}
	exe := filepath.Join(installDir, "resources", "umid", "runtime-info.exe")
	if _, err := os.Stat(exe); err != nil {
		return out
	}
	cmd := exec.Command(exe, "--account-stdin")
	cmd.Dir = filepath.Dir(exe)
	cmd.Stdin = strings.NewReader("")
	done := make(chan struct{})
	var outBytes []byte
	var err error
	go func() {
		outBytes, err = cmd.Output()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		return out
	}
	if err != nil && len(outBytes) == 0 {
		return out
	}
	// 取最后一行可解析的 JSON
	lines := strings.Split(strings.ReplaceAll(string(outBytes), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var data map[string]any
		if json.Unmarshal([]byte(line), &data) != nil {
			continue
		}
		for src, dst := range map[string]string{
			"machineToken": "Cosy-MachineToken",
			"machineCode":  "Cosy-MachineCode",
			"machineType":  "Cosy-MachineType",
		} {
			if v, ok := data[src].(string); ok && v != "" {
				out[dst] = v
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

// QoderAuthFileModTime 返回最新 auth.v1.dat 的修改时间。
//
// 用途：Qoder 桌面客户端把令牌缓存在内存里，只有登录/退出等时机才写回磁盘。
// 当磁盘令牌已过期而客户端界面仍正常时，用文件时间可以判定「客户端没落盘」，
// 从而给出「完全退出后重开客户端」的准确提示。
func QoderAuthFileModTime() time.Time {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return time.Time{}
	}
	roots, _ := filepath.Glob(filepath.Join(appdata, "com.qodercn.app*", "auth.v1.dat"))
	var newest time.Time
	for _, p := range roots {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest
}
