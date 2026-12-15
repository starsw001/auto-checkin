# AI 签到 · auto-checkin

> 14 个国内 AI 产品/开发者平台的每日自动签到与积分领取工具。账号各登各的，登录态只保存在你自己的电脑上。

界面用 Electron，业务逻辑在 Go 核心里（凭据读取、协议请求、签到编排），两者通过子进程 + JSON 通信：Electron 启动 `checkin-cli` 并读取它 stdout 上的 JSON。**没有服务端，不收集任何账号数据。**

## 支持的平台（14 个）

| 平台 | 登录方式 | 说明 |
|---|---|---|
| WorkBuddy / CodeBuddy | 网页登录 | 签到、积分；成长中心需桌面客户端令牌 |
| 智谱清言 | 扫码登录 | 也支持手动配置令牌、读取桌面端会话 |
| Qoder CN | 网页登录 / 客户端 | 优先网页，客户端令牌作为回退 |
| Trae CN | 网页登录 | 领取失败自动回退桌面端令牌 |
| 秒悟 Meoo | 网页登录 | 每日首次登录自动到账 |
| MiniMax Code | 网页登录 | 网页优先，客户端会话回退 |
| 讯飞星辰 AStudio | 网页登录 | 无网页会话时回退客户端会话 |
| 百度搭子 DuMate | 桌面客户端 | 需先安装并登录客户端 |
| 魔搭 ModelScope | 网页登录 | 需先完成实名认证 |
| WPS 灵犀 | 网页登录 | 手机号 / WPS 账号 |
| 商汤小浣熊 | 网页登录 | 每日自动领积分 |
| 华为码道 | 网页登录 | 24 小时滚动窗口，未到时间自动重试 |
| 豆包（个人版） | 网页登录 | 活动组签到，幂等领取 + 回读确认；部分账号仅电脑版投放签到，网页端会提示去电脑版签到 |
| 天翼 AI（TeleAgent） | 网页登录 | 积分福利社每日活动，双接口前缀自动回退；登录态在 teleai.com.cn / ctyun.cn / 189.cn 多域 |

## 功能特性

- **自动签到**：每天 08:00 / 17:00 定时执行；打开软件时也会立即跑一次。
- **登录即领取**：完成网页登录后立即领取当日积分；遇到 24 小时滚动窗口未到（如华为码道），每 5 分钟自动重试，最多 6 次。
- **会话巡检**：每小时检查网页登录态，过期时先尝试静默续期，失败才提示重新登录。
- **积分管理**：余额快照、积分明细、到期提醒（24 小时内到期会通知）。
- **成长中心**：WorkBuddy 旅行礼物 / 任务 / 补登 / 盲盒自动领取。
- **登录态零外传**：只写本机数据目录，卸载时保留，可手动删除。

## 安装使用

Windows：运行 `AI签到-<版本>-x64.exe`，按向导安装。首次打开时全部平台为「未登录」，按界面提示逐个登录即可。

macOS：使用通用版 `AI签到-<版本>-universal.dmg`（同时支持 Apple Silicon 与 Intel）。未签名，首次打开需右键 →「打开」，或执行：

```bash
xattr -dr com.apple.quarantine "/Applications/AI 签到.app"
```

macOS 上依赖 Windows 客户端的平台（Qoder 桌面令牌、百度搭子、WorkBuddy 成长中心客户端令牌）不可用，网页登录类平台正常。

## 数据目录

| 平台 | 路径 |
|---|---|
| Windows | `%LOCALAPPDATA%\AICheckin` |
| macOS | `~/Library/Application Support/AICheckin` |
| 覆盖 | 环境变量 `CHECKIN_DATA_DIR` |

内含：配置、签到日志、会话文件（`web_<site>.json`）、积分快照。**不含明文账号密码**。

## 从源码构建

前置：Go 1.22+、Node 20+。

```bash
# 1) Go 核心
go build -o checkin-cli.exe .          # Windows
GOOS=darwin GOARCH=arm64 go build -o checkin-cli-darwin .   # macOS

# 2) 桌面端
cd desktop
npm ci
npm run dist                            # Windows：NSIS 安装包
npx electron-builder --mac --universal   # macOS：通用版 dmg + zip（需在 macOS 上执行）
```

### 发新版时清理旧版本（Windows）

打包产物按 `dist-vN` 归档。发新版前先清理旧版本，避免磁盘堆积和句柄占用：

```bash
# 在项目根目录执行：结束旧版本正在运行的进程 + 关闭资源管理器/索引器持有的句柄 + 旧版本移入回收站
go run ./tools/cleanupdist -kill          # 保留版本号最大的，清理其余 dist-v*
go run ./tools/cleanupdist -kill -keep dist-v56   # 指定保留某个版本
go run ./tools/cleanupdist -dry-run       # 先看会清理什么，不实际操作
```

工具会扫描并关闭 `explorer.exe` / `workbuddy-app.exe` 等持有的句柄——这正是 `app.asar` 无法删除的根因（不是签到软件占用）。清理采用回收站（可恢复），不直接删除。

macOS 通用版需要先把两架构核心合并：

```bash
GOOS=darwin GOARCH=arm64 go build -o checkin-cli-arm64 .
GOOS=darwin GOARCH=amd64 go build -o checkin-cli-amd64 .
lipo -create -output checkin-cli-darwin checkin-cli-arm64 checkin-cli-amd64
```

CI：`.github/workflows/build-mac.yml` 用 `macos-14` runner 自动产出通用版 dmg/zip，可在 Actions 的 Artifacts 下载。

## 测试

```bash
go test ./...                                  # Go 核心（适配器、引擎、凭据）
node --test desktop/uninstall-helper.test.js   # 卸载清理脚本
```

## 目录结构

```
main.go / cmd_json.go     命令行入口与 JSON 子命令（Electron 调用的接口）
internal/adapter/         各平台协议实现（签到、余额、登录校验）
internal/credential/      凭据解析：网页会话、桌面端令牌、DPAPI 解密
internal/engine/          签到编排：解析凭据 → 执行 → 归一化结果、失败回退
internal/app/             聚合入口（全量签到、单产品签到、健康巡检）
internal/crypto/          平台加密（DPAPI / AES-GCM）
internal/tray/            Windows 原生托盘（Electron 之外的备用入口）
desktop/                  Electron 主进程、渲染层、打包配置
tools/                    构建与清理工具（cleanupdist、md2pdf）
```

## 常见问题

**WorkBuddy 已登录但仍提示需要登录？** 客户端令牌与网页令牌是两套体系：签到/积分走网页登录，成长中心走客户端令牌，两者都要。

**Trae CN 领取报 9004？** 平台改版后网页领取接口已停用（每日 50 积分 + 会员 100），程序会自动改用 Trae CN 客户端桌面端令牌领取；若令牌失效（1001），打开并登录 Trae CN 客户端（保持运行）刷新令牌即可。

**换电脑要重新登录吗？** 要，登录态不跟着走。

**卸载会留残留吗？** 卸载脚本会结束进程、调用系统卸载器，并清空整个安装目录（含空文件夹），不残留。

## 许可

仅供个人学习与自用。
