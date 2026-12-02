# AI 签到 · 桌面界面（Electron）

界面用 Electron 实现，业务逻辑仍在 Go 核心里（DPAPI 解密、桌面端登录态读取、
签到接口）。两者通过**子进程 + JSON**通信，Go 核心保持单一职责，也方便继续用
命令行跑。

## 目录结构

```
desktop/
├── main.js            主进程：窗口、托盘、IPC、定时任务
├── preload.js         预加载：contextBridge 暴露最小接口（不开 nodeIntegration）
├── renderer/
│   ├── index.html     界面结构
│   ├── styles.css     主题与样式（深色为主，跟随系统浅色）
│   └── app.js         渲染逻辑：拉数据、渲染、交互
└── assets/            应用图标与托盘图标
```

## 运行（开发）

```bash
cd desktop
npm install
npm start
```

> **国内网络**：`npm install` 时 Electron 二进制默认从 GitHub 下载，可能很慢或失败。
> 用镜像：
> ```bash
> ELECTRON_MIRROR=https://cdn.npmmirror.com/binaries/electron/ npm install
> ```
> 若 `npm install` 提示已是最新但 `node_modules/electron/dist` 不存在，
> 手动补一次：`ELECTRON_MIRROR=... node node_modules/electron/install.js`

> **注意**：本机环境里若设置了 `ELECTRON_RUN_AS_NODE=1`，Electron 会退化成纯
> Node（`require('electron')` 拿不到 `ipcMain`）。启动前先 `unset ELECTRON_RUN_AS_NODE`。

开发模式下 Electron 会调用**上级目录**的 `checkin-cli.exe`，请先构建：

```bash
cd .. && go build -ldflags="-s -w" -o checkin-cli.exe .
```

## 打包

```bash
cd desktop
ELECTRON_MIRROR=https://cdn.npmmirror.com/binaries/electron/ \
ELECTRON_BUILDER_BINARIES_MIRROR=https://cdn.npmmirror.com/binaries/electron-builder/ \
npx electron-builder --win --x64
```

产物在 `desktop/dist/`：NSIS 安装包 + 解包版目录。Go 核心会随包放在
`resources/go/checkin-cli.exe`。

## 与 Go 核心的接口

| 命令 | 作用 |
|---|---|
| `checkin-cli.exe json` | 各产品登录态（账号、ID、有效期、头像 URL…） |
| `checkin-cli.exe checkin-json` | 执行一次签到并返回结果 |
| `checkin-cli.exe login-json 智谱清言` | 登录：先读桌面端登录态，失败再走网页扫码 |
| `checkin-cli.exe config-json` | 读取配置（定时签到时间等） |
| `checkin-cli.exe open-log` | 用系统默认程序打开日志 |

## 安全约定

- `contextIsolation: true`、`nodeIntegration: false`，渲染进程只能通过
  `preload.js` 暴露的 `window.api` 调用主进程。
- 页面 CSP：`default-src 'self'`，图片只允许 `https:`/`data:`。
- 渲染进程不直接执行任何外部命令，所有子进程调用都发生在主进程，且参数固定。
