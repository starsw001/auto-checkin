# macOS 版构建说明

Windows 上**无法**生成 macOS 安装包（`dmg` 依赖 `hdiutil`、签名依赖 `codesign`，均只在 macOS 提供）。
因此 macOS 版需要在 Mac 或 macOS CI 上出包。代码已做好跨平台适配，可直接构建。

## 一、已验证的部分

| 检查项 | 结果 |
|---|---|
| Go 核心交叉编译 `darwin/arm64` | 通过 |
| Go 核心交叉编译 `darwin/amd64` | 通过 |
| Windows 版构建与全部单测 | 通过（未受改动影响） |
| Electron 主进程/预加载脚本语法 | 通过 |

## 二、在 Mac 上构建（约 5 分钟）

前置：Xcode Command Line Tools（`xcode-select --install`）、Node 20+、Go 1.22+。

```bash
# 1) 取代码
git clone <仓库地址> && cd auto-checkin

# 2) 编 Go 核心并合并为「通用二进制」（同时含 Apple Silicon 与 Intel）
GOOS=darwin GOARCH=arm64 go build -o checkin-cli-arm64 .
GOOS=darwin GOARCH=amd64 go build -o checkin-cli-amd64 .
lipo -create -output checkin-cli-darwin checkin-cli-arm64 checkin-cli-amd64
lipo -info checkin-cli-darwin        # 应显示 x86_64 arm64

# 3) 装依赖并出包（通用版：一个 dmg 支持全部 Mac）
cd desktop
npm ci
npx electron-builder --mac --universal
```

产物在 `desktop/dist/`：`AI签到-1.0.0-universal.dmg` 与同名 zip。**一个包同时支持 M 系列与 Intel 机型**，无需分开发。

## 三、用 GitHub Actions 出包（没有 Mac 时）

仓库已带 `.github/workflows/build-mac.yml`：推送到 GitHub 后，在 Actions 页面点 **Run workflow**，
完成后在 Artifacts 下载 `aicheckin-macos-universal`（含 dmg 与 zip）。
工作流使用 `macos-14`（Apple Silicon）runner：先分别编 arm64/amd64 再用 `lipo` 合并，
最后 `electron-builder --mac --universal` 出包，并校验应用内 Go 核心确为通用二进制。

## 四、签名与公证

当前配置 `"identity": null`，即**不签名**。未签名应用在别的 Mac 上首次打开会被 Gatekeeper 拦：

- 右键点击 App →「打开」→「打开」，即可放行一次；
- 或在终端执行：`xattr -dr com.apple.quarantine /Applications/AI\ 签到.app`。

若你有 Apple Developer 账号，把 `desktop/package.json` 的 `mac.identity` 改为证书名，
并补 `notarize` 配置即可消除该提示。

## 五、macOS 上的功能差异（重要）

桌面端凭据读取大量依赖 Windows 专有机制（DPAPI 加密、注册表、固定安装路径）。macOS 上：

**可用（网页登录类，9 个）**

| 平台 | 说明 |
|---|---|
| WorkBuddy/CodeBuddy | 网页登录可签到、查积分；成长中心需 Windows 客户端令牌 |
| Trae CN | 网页登录可查状态与积分；领取失败会自动回退桌面端（Mac 无桌面端，则提示手动签到） |
| MiniMax Code | 网页登录 |
| 讯飞星辰 AStudio | 网页登录 |
| 魔搭 ModelScope / WPS 灵犀 / 商汤小浣熊 / 秒悟 Meoo | 网页登录 |
| 智谱清言 | 扫码登录（桌面端会话读取仅 Windows） |

**不可用（依赖 Windows 客户端，3 个）**

- Qoder CN 桌面端令牌（网页登录仍可用）
- 百度搭子 DuMate（本地加解密依赖 Windows 路径与凭据）
- WorkBuddy 成长中心的「桌面客户端令牌」部分

界面上这些平台会显示「未登录」或给出明确提示，不会导致软件异常。

## 六、其他平台差异

- **卸载**：macOS 直接把「AI 签到」拖到废纸篓即可，应用内「卸载软件」按钮会隐藏。
- **数据目录**：`~/Library/Application Support/AICheckin`（与 Windows 的 `%LOCALAPPDATA%\AICheckin` 对应）。
- **托盘**：macOS 菜单栏图标由 Electron 提供，Go 侧原生托盘仅在 Windows 编译。
