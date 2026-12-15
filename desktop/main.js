// AI 签到 · Electron 主进程
//
// 界面用 Electron 重写，业务逻辑仍在 Go 核心里（DPAPI 解密、桌面端登录态
// 读取、签到接口），两者通过子进程 + JSON 通信：Electron 启动
// checkin-cli.exe 并读取它 stdout 上的 JSON。
const { app, BrowserWindow, Tray, Menu, ipcMain, dialog, nativeImage, shell, Notification, session } = require('electron');
const path = require('path');
const fs = require('fs');
const { spawn } = require('child_process');
const uninstallHelper = require('./uninstall-helper');

// WEB_SITE_PRODUCTS 把登录站点 id 映射到 Go 侧的产品名（用于登录后立即签到）。
const WEB_SITE_PRODUCTS = {
  minimax: 'MiniMax Code',
  workbuddy: 'WorkBuddy/CodeBuddy',
  trae: 'Trae CN',
  astudio: '讯飞星辰 AStudio',
  modelscope: '魔搭 ModelScope',
  lingxi: 'WPS 灵犀',
  raccoon: '商汤小浣熊',
  huawei: '华为码道',
  doubao: '豆包',
  teleagent: '天翼 AI'
};

// dataDir 返回 Go 核心使用的数据目录（与 internal/datadir 保持一致）。
function dataDir() {
  if (process.env.CHECKIN_DATA_DIR) return process.env.CHECKIN_DATA_DIR;
  if (process.platform === 'darwin') {
    // 与 internal/datadir 的 darwin 分支保持一致
    return path.join(process.env.HOME || '', 'Library', 'Application Support', 'AICheckin');
  }
  const base = process.env.LOCALAPPDATA || process.env.APPDATA || '';
  return base ? path.join(base, 'AICheckin') : '.';
}

// hasWebSession 判断某个站点是否已经保存过网页登录态。
function hasWebSession(site) {
  try { return fs.existsSync(path.join(dataDir(), 'web_' + site + '.json')); } catch (_) { return false; }
}

// 通用 Web 站点登录配置。B 类平台（手机号+验证码）都通过这张表驱动内嵌浏览器，
// 避免为每个站点复制一份登录窗口代码。Go 侧用同一个 site id 读取 cookie 会话。
//
// 注意：这张表内联在 main.js 里，不再单独拆成文件——打包时 electron-builder
// 只按 package.json 的 files 白名单收集文件，多一个文件就可能漏掉并导致
// 「Cannot find module」启动崩溃（2026-11-22 踩过）。
const WEB_SITES = {
  // MiniMax Code 网页端：登录态写在 localStorage（_token + user_detail_agent），
  // 不在 cookie。persistSession 会按 localStorageKeys 从页面读取；签名与签到接口
  // 与桌面端完全一致，网页 token 直接复用。
  minimax:     { url: 'https://agent.minimax.cn/',          domains: ['minimax.cn', 'minimaxi.com'], localStorageKeys: ['_token', 'user_detail_agent'], localStorageToken: '_token', localStorageRequired: ['_token', 'user_detail_agent'],
                 title: '登录 MiniMax Code', hint: '请用手机号+验证码登录 MiniMax Code 网页端' },
  // WorkBuddy 官网登录走同域 Cookie（/console/account 校验），不再依赖客户端本地
  // 加密登录态文件——不同电脑的安装目录/客户端版本会让那份文件位置不稳定。
  workbuddy:   { url: 'https://www.workbuddy.cn/login?platform=website&state=2&redirect_uri=https%3A%2F%2Fwww.workbuddy.cn%2F&product=workbuddy',
                 domains: ['workbuddy.cn'],             loginPath: '/login',
                 title: '登录 WorkBuddy', hint: '请用微信扫码或手机号登录 WorkBuddy 官网' },
  // Trae CN 网页端：站点 Cookie 换 Cloud-IDE-JWT 后调签到/余额接口（免设备号）。
  // 登录完成后由 Go 侧 CheckLogin 校验通过才落盘，故不需要 loginPath/sessionCookie。
  trae:        { url: 'https://www.trae.cn/agent',      domains: ['trae.cn'],
                 title: '登录 Trae CN', hint: '请用手机号或扫码登录 Trae 网页端' },
  qwenwork:    { url: 'https://qwenwork.cn/',           domains: ['qwenwork.cn'],            title: '登录千问办公',   hint: '请用手机号+验证码登录千问办公' },
  doubaowork:  { url: 'https://www.doubao.com/work/',   domains: ['doubao.com'],             title: '登录豆包工作',   hint: '请用手机号+验证码登录豆包' },
  coze:        { url: 'https://www.coze.cn/',           domains: ['coze.cn'],                title: '登录扣子 Coze',  hint: '请用手机号+验证码登录扣子' },
  // AStudio 网页端：SSO 登录后在 agent.xfyun.cn 写入 ssoSessionId / account_id，
  // 业务接口与桌面端同源（/xingchen-studio/*），只是身份头换成 clientType=23。
  astudio:     { url: 'https://agent.xfyun.cn/overview/',  domains: ['xfyun.cn'],               title: '登录讯飞星辰',   hint: '请用手机号登录讯飞星辰 AStudio 网页端' },
  modelscope:  { url: 'https://www.modelscope.cn/',     domains: ['modelscope.cn'],          sessionCookie: 'm_session_id', title: '登录魔搭 ModelScope', hint: '请登录魔搭（需实名）；令牌放 m_session_id cookie' },
  // 灵犀：www.lingxi.cn 只是营销官网（介绍页），真正的产品工作台在
  // lingxi.wps.cn —— 签到接口也在该域下，登录必须在这里完成才能拿到
  // wps_sid（否则 cookie 落在 lingxi.cn 域，接口不认）。
  lingxi:      { url: 'https://lingxi.wps.cn/',          domains: ['wps.cn', 'lingxi.cn'],    sessionCookie: 'wps_sid',      title: '登录 WPS 灵犀',  hint: '请用手机号/WPS 账号登录灵犀' },
  // 小浣熊必须进 /login 页：首页不会发起登录流程，拿不到会话 cookie。
  // redirect_url 指回 work 工作台，登录后直接落到产品页。
  //
  // loginPath + sessionCookie 两个门槛缺一不可：
  //   loginPath    —— 登录页一加载就会写跟踪 cookie，若只按 cookie 判定，
  //                   用户还没输手机号就会被当成「登录完成」而关窗。
  //   sessionCookie —— xhx_token 是登录成功后下发的 JWT（实测 432 字符），
  //                   出现它才代表真的登录了。
  raccoon:     { url: 'https://xiaohuanxiong.com/login?product_code=work&redirect_url=https%3A%2F%2Fxiaohuanxiong.com%2Fwork%2Fhome%3Flang%3Dzh&lang=zh',
                 domains: ['xiaohuanxiong.com'],      loginPath: '/login',    sessionCookie: 'xhx_token',
                 title: '登录商汤小浣熊', hint: '请用手机号+验证码登录小浣熊' },
  // 华为码道走华为云统一登录（auth.huaweicloud.com），登录成功后由 service
  // 参数带回 devcloud 的 chat 工作台。loginPath 用 '/login' 同时覆盖
  // /authui/login.html 与 #/login 两种形态。
  // 不设 sessionCookie：华为云下发多个 cftk/HWSSO* cookie，名字待实测；
  // 登录态有效性由后端 ValidateSession（查 sso/user）把关。
  huawei:      { url: 'https://auth.huaweicloud.com/authui/login.html?service=https%3A%2F%2Fdevcloud.cn-north-4.huaweicloud.com%2Fchat%2Fhome%3FopenWelfare%3Dtrue#/login',
                 domains: ['huaweicloud.com'],        loginPath: '/login',
                 title: '登录华为码道', hint: '请用手机号+验证码登录华为云账号' },
  // 豆包个人版：签到活动走 www.doubao.com 的登录 cookie（须含 sessionid）。
  // 只有个人版有签到；工作版/飞书企业号没有，适配器会识别并提示。
  // sessionCookie 用 sessionid 判定真正登录，避免登录页跟踪 cookie 误判。
  doubao:      { url: 'https://www.doubao.com/chat/', domains: ['doubao.com'],
                 sessionCookie: 'sessionid', title: '登录豆包', hint: '请用手机号+验证码或扫码登录豆包个人版（www.doubao.com）' },
  // 天翼 AI TeleAgent（2026-12-15 实测修正）：
  //   - cookie 落在 .teleai.com.cn：operToken / operationToken，两者都要收；
  //   - 中国电信统一登录会跳到 pc.ctyun.cn / www.teleai.com.cn，这些域也要收，
  //     否则登录后跳回来时拿不到会话；
  //   - localStorage 真实键是 operToken / consoleDataKey / custom_session_id
  //     （不是早期猜的 user_token/sso_token）。
  // sessionCookie 用 operToken 判定真正登录：登录页跟踪 cookie 很多，只按
  // 「有 cookie」会过早误判。该 cookie 登录后必定下发。
  teleagent:   { url: 'https://agent.teleai.com.cn/meter/teleagent-login/login',
                 domains: ['teleai.com.cn', 'ctyun.cn', '189.cn'],
                 localStorageKeys: ['operToken', 'operationToken', 'consoleDataKey', 'custom_session_id'],
                 sessionCookie: 'operToken',
                 checkCookie: 'operationToken',
                 title: '登录天翼 AI', hint: '请用手机号+验证码或扫码登录天翼 AI（TeleAgent）' }
};

let win = null;
let tray = null;
let quitting = false;

// ---------------------------------------------------------------- Go 后端

// goBinary 返回 Go 核心可执行文件的路径。
function goBinary() {
  // Windows 用 .exe，macOS/Linux 无扩展名；打包后都放在 resources/go 下。
  const name = process.platform === 'win32' ? 'checkin-cli.exe' : 'checkin-cli';
  if (app.isPackaged) return path.join(process.resourcesPath, 'go', name);
  return path.join(__dirname, '..', name);
}

// CHROME_UA 是标准 Chrome 的用户代理。Electron 默认 UA 带 `Electron/xx` 与小写
// `chrome/`，会被阿里云 SSO（秒悟 / Qoder 登录页）的 WAF 判为自动化并回 500
// （"The request was rejected because the header value ..."）。登录窗口统一换用
// 这个 UA，效果等同于用普通 Chrome 打开网页。
const CHROME_UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 ' +
  '(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

// useChromeUA 让指定 session 用标准 Chrome UA 访问登录页，规避阿里云 WAF。
function useChromeUA(ses) {
  try { ses.setUserAgent(CHROME_UA); } catch (_) { /* 忽略 */ }
  // 补齐中文 Accept-Language，进一步贴近普通浏览器，降低被 WAF 拦截概率。
  try {
    ses.webRequest.onBeforeSendHeaders(
      { urls: ['https://*/*'] },
      (details, callback) => {
        const headers = Object.assign({}, details.requestHeaders);
        if (!headers['Accept-Language']) headers['Accept-Language'] = 'zh-CN,zh;q=0.9,en;q=0.8';
        callback({ requestHeaders: headers });
      });
  } catch (_) { /* 忽略 */ }
}

// runGo 调用 Go 核心的子命令并解析其 JSON 输出。
function runGo(args, { timeout = 180000 } = {}) {
  return new Promise((resolve, reject) => {
    let child;
    try {
      child = spawn(goBinary(), args, { windowsHide: true });
    } catch (err) {
      reject(err);
      return;
    }
    let out = '';
    let err = '';
    const timer = setTimeout(() => {
      try { child.kill(); } catch (_) { /* ignore */ }
      reject(new Error('操作超时'));
    }, timeout);

    child.stdout.on('data', (d) => { out += d.toString(); });
    child.stderr.on('data', (d) => { err += d.toString(); });
    child.on('error', (e) => { clearTimeout(timer); reject(e); });
    child.on('close', (code) => {
      clearTimeout(timer);
      const text = out.trim();
      if (text) {
        try {
          resolve(JSON.parse(text));
          return;
        } catch (_) { /* 非 JSON 输出 */ }
      }
      if (code === 0) {
        resolve({ ok: true, output: text });
      } else {
        reject(new Error(err.trim() || text || `Go 核心退出码 ${code}`));
      }
    });
  });
}

// ------------------------------------------------------------------ 窗口

function createWindow() {
  win = new BrowserWindow({
    // 默认比网页登录弹窗（960×700）大一圈，避免弹窗盖住主界面、按钮点不到。
    width: 1280,
    height: 800,
    minWidth: 1080,
    minHeight: 720,
    frame: false,
    show: false,
    backgroundColor: '#0f1117',
    title: 'AI 签到',
    icon: path.join(__dirname, 'assets', 'icon.png'),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: false
    }
  });

  win.loadFile(path.join(__dirname, 'renderer', 'index.html'));
  win.once('ready-to-show', () => win.show());
  win.on('close', (e) => {
    if (!quitting) {
      e.preventDefault();
      win.hide();
    }
  });
}

function showWindow() {
  if (!win) return;
  if (win.isMinimized()) win.restore();
  win.show();
  win.focus();
}

// ------------------------------------------------------------------ 托盘

function createTray() {
  const iconPath = path.join(__dirname, 'assets', 'tray.png');
  const icon = nativeImage.createFromPath(iconPath);
  tray = new Tray(icon.isEmpty() ? nativeImage.createEmpty() : icon);
  tray.setToolTip('AI 签到 · 国内 AI 产品每日自动签到');
  refreshTrayMenu();
  tray.on('click', showWindow);
}

function refreshTrayMenu(state) {
  if (!tray) return;
  const template = [];
  if (state) {
    template.push({ label: state, enabled: false });
    template.push({ type: 'separator' });
  }
  template.push(
    { label: '显示主窗口', click: showWindow },
    { type: 'separator' },
    { label: '立即签到', click: () => send('menu', 'checkin') },
    { label: '刷新账号信息', click: () => send('menu', 'refresh') },
    { type: 'separator' },
    { label: '打开日志', click: () => runGo(['open-log']).catch(() => {}) },
    { type: 'separator' },
    { label: '卸载软件…', click: () => { doUninstall().catch(() => {}); } },
    { label: '退出', click: () => { quitting = true; app.quit(); } }
  );
  tray.setContextMenu(Menu.buildFromTemplate(template));
}

function send(channel, payload) {
  if (win && !win.isDestroyed()) win.webContents.send(channel, payload);
}

// ------------------------------------------------------------------ IPC

ipcMain.handle('accounts', () => runGo(['json']));
ipcMain.handle('checkin', () => runGo(['checkin-json']));
ipcMain.handle('login', (_e, product) => runGo(['login-json', product || '智谱清言']));
ipcMain.handle('login-qoder', async () => {
  // Qoder 的签到只能走桌面端令牌：网页登录救不了 401（活动接口只认 Bearer）。
  // 用户点「重新登录」时先给出正确指引，避免被引到「网页已登录却仍然失败」的死胡同。
  const r = await runGo(['accounts-json'], { timeout: 120000 }).catch(() => null);
  const q = ((r && r.products) || []).find((p) => p && p.name === 'Qoder CN');
  const exp = q && q.account && q.account.expireAt ? new Date(q.account.expireAt) : null;
  if (exp && exp.getTime() < Date.now()) {
    const answer = await dialog.showMessageBox(win || null, {
      type: 'info',
      buttons: ['知道了', '仍然打开网页登录', '取消'],
      defaultId: 0,
      cancelId: 2,
      title: 'Qoder CN 令牌已过期',
      message: 'Qoder 的签到依赖桌面客户端令牌，网页登录无法用于签到。',
      detail: `当前令牌已于 ${exp.toLocaleString('zh-CN')} 到期。\r\n` +
        '请完全退出 Qoder 客户端（托盘右键退出，不要只关窗口）后重新打开，' +
        '客户端会把刷新后的令牌写回磁盘，本软件随后即可自动签到。'
    });
    if (answer.response === 0) {
      return { ok: false, message: '请完全退出并重新打开 Qoder 客户端以刷新令牌' };
    }
    if (answer.response === 2) return { ok: false, cancelled: true };
  }
  return loginQoderWeb();
});
ipcMain.handle('login-meoo', () => loginMeooWeb());
ipcMain.handle('login-web', (_e, site) => loginWebSite(site));
ipcMain.handle('open-log', () => runGo(['open-log']));
ipcMain.handle('growth', () => runGo(['growth-json'], { timeout: 300000 }));
ipcMain.handle('config', () => runGo(['config-json']));
ipcMain.handle('session-health', () => runGo(['session-health-json']));
ipcMain.handle('expiry-check', () => runGo(['expiry-json']));
ipcMain.handle('credit-details', () => runGo(['credit-details-json'], { timeout: 120000 }));
ipcMain.handle('task-center', () => runGo(['task-center-json'], { timeout: 120000 }));

// doUninstall 弹出确认框；确认后启动独立清理脚本并退出自身。
// 清理脚本会等待本进程退出，再调用 NSIS 卸载器并删除整个安装目录。
async function doUninstall() {
  if (!app.isPackaged) {
    return { ok: false, message: '开发模式不支持卸载，请在安装包运行的版本中使用' };
  }
  if (process.platform === 'darwin') {
    // macOS 的 .app 是单文件包：把应用拖到废纸篓即为卸载，
    // 不需要（也不应该）由程序自己删除正在运行的 bundle。
    return { ok: false, message: 'macOS 请关闭软件后，把「AI 签到」从「应用程序」拖到废纸篓即可完成卸载' };
  }
  const exePath = app.getPath('exe');
  const installDir = path.dirname(exePath);
  if (!uninstallHelper.isSafeInstallDir(installDir, exePath)) {
    return { ok: false, message: '无法确认安装目录，已取消卸载以防误删' };
  }
  const answer = await dialog.showMessageBox(win || null, {
    type: 'warning',
    buttons: ['确认卸载', '取消'],
    defaultId: 1,
    cancelId: 1,
    title: '卸载 AI 签到',
    message: '确定要卸载 AI 签到吗？',
    detail: '软件会自动关闭，调用系统卸载程序，并删除整个安装文件夹内的全部文件。\r\n' +
           '账号登录态和签到日志保存在用户目录，不会被删除。此操作不可撤销。'
  });
  if (answer.response !== 0) return { ok: false, cancelled: true };

  const uninstallerPath = uninstallHelper.findUninstaller(installDir);
  const result = uninstallHelper.startUninstall({
    installDir,
    exePath,
    pid: process.pid,
    uninstallerPath
  });
  setTimeout(() => { quitting = true; app.quit(); }, 400);
  return { ok: true, ...result };
}

ipcMain.handle('uninstall', doUninstall);

ipcMain.on('window', (_e, action) => {
  if (!win) return;
  switch (action) {
    case 'minimize': win.minimize(); break;
    case 'maximize':
      if (win.isMaximized()) win.unmaximize(); else win.maximize();
      break;
    case 'close': win.hide(); break;
    default: break;
  }
});

ipcMain.on('tray-state', (_e, state) => refreshTrayMenu(state));

ipcMain.on('open-external', (_e, url) => {
  if (typeof url === 'string' && /^https?:\/\//i.test(url)) shell.openExternal(url);
});

// ---------------------------------------------------------------- Qoder Web 登录

// loginQoderWeb 打开内嵌浏览器让用户自己完成手机号+验证码登录（阿里 SSO），
// 登录成功后从持久化 session 读取 qoder.cn 的 cookie 与 CSRF，交给 Go 核心保存。
// 用 persist 分区是为了让登录态跨重启保留，下次不必重复登录。
let qoderLoginWin = null;

function loginQoderWeb() {
  return new Promise((resolve, reject) => {
    if (qoderLoginWin && !qoderLoginWin.isDestroyed()) {
      qoderLoginWin.focus();
      resolve({ ok: false, message: '登录窗口已打开' });
      return;
    }
    const ses = require('electron').session.fromPartition('persist:qoder-login');
    useChromeUA(ses);
    const START_URL = 'https://qoder.cn/users/sign-in?oauth_callback=' +
      encodeURIComponent('https://qoder.cn/account/usage');
    const child = new BrowserWindow({
      width: 480,
      height: 720,
      title: '登录 Qoder CN',
      icon: path.join(__dirname, 'assets', 'icon.png'),
      webPreferences: { nodeIntegration: false, contextIsolation: true, session: ses }
    });
    qoderLoginWin = child;
    let settled = false;
    let checkTimer = null;

    const finish = (ok, payload) => {
      if (settled) return;
      settled = true;
      if (checkTimer) clearInterval(checkTimer);
      try { child.removeAllListeners(); } catch (_) {}
      try { child.close(); } catch (_) {}
      qoderLoginWin = null;
      if (ok) resolve(payload); else reject(new Error(payload && payload.message ? payload.message : '登录未完成'));
    };

    // 存 cookie 并通知 Go：按域分别收集 qoder cookie，拼成各自的 Cookie 头。
    const persistSession = async () => {
      const all = await ses.cookies.get({});
      const relevant = all.filter((c) => /(^|\.)qoder\.(cn|com\.cn)$/.test(c.domain || ''));
      const byDomain = {};
      for (const c of relevant) {
        const domain = (c.domain || '').replace(/^\./, '');
        (byDomain[domain] = byDomain[domain] || []).push(`${c.name}=${c.value}`);
      }
      const cookiesByDomain = {};
      for (const [domain, parts] of Object.entries(byDomain)) {
        cookiesByDomain[domain] = parts.join('; ');
      }
      const flat = relevant.map((c) => `${c.name}=${c.value}`).join('; ');
      const csrfCookie = relevant.find((c) => c.name === 'qoder_csrf_token');
      if (!flat) return false;
      const sess = {
        cookie: flat,
        csrf: csrfCookie ? csrfCookie.value : '',
        cookiesByDomain
      };
      const result = await runGoWithInput(['qoder-web-save-cookie'], sess);
      if (!result || result.ok === false) {
        throw new Error(result && result.error ? result.error : '保存登录态失败');
      }
      return result;
    };

    // 轮询检查是否已经登录成功：oauth_callback 会让浏览器在登录完成后
    // 跳回 /account/usage，这是最可靠的完成信号。再要求存在 qoder cookie
    // 兜底，避免误判（登录页本身在 sign-in，不会命中 usage）。
    checkTimer = setInterval(async () => {
      try {
        const url = child.webContents.getURL() || '';
        const onUsage = /qoder\.(cn|com\.cn)\/account\/usage/.test(url) ||
          /qoder\.(cn|com\.cn)\/$/.test(url);
        if (!onUsage) return;
        const all = await ses.cookies.get({});
        const hasQoderCookie = all.some((c) =>
          /(^|\.)qoder\.(cn|com\.cn)$/.test(c.domain || '') && c.value);
        if (!hasQoderCookie) return;
        const result = await persistSession();
        finish(true, { ok: true, credits: result && result.credits });
      } catch (_) { /* 登录过程中读取失败属正常，继续轮询 */ }
    }, 1200);

    child.on('closed', () => {
      if (checkTimer) clearInterval(checkTimer);
      if (!settled) finish(false, { message: '登录窗口已关闭（未完成登录）' });
    });

    child.loadURL(START_URL).catch((err) => {
      finish(false, { message: '打开登录页失败：' + (err && err.message ? err.message : err) });
    });
  });
}

// ---------------------------------------------------------------- 秒悟 Web 登录

// loginMeooWeb 打开内嵌浏览器让用户完成秒悟的阿里云 SSO / 手机号登录。
// 秒悟每天首次登录自动发放积分，所以「登录成功」即视为完成签到；这里
// 收集 meoo.com cookie，交给 Go 校验用户并触发 /api/mc/entitlement/init。
let meooLoginWin = null;

function loginMeooWeb() {
  return new Promise((resolve, reject) => {
    if (meooLoginWin && !meooLoginWin.isDestroyed()) {
      meooLoginWin.focus();
      resolve({ ok: false, message: '登录窗口已打开' });
      return;
    }
    const ses = require('electron').session.fromPartition('persist:meoo-login');
    useChromeUA(ses);
    const START_URL = 'https://meoo.com/api/auth/login_redirect?redirect=%2F';
    const child = new BrowserWindow({
      width: 960,
      height: 700,
      title: '登录秒悟 Meoo',
      icon: path.join(__dirname, 'assets', 'icon.png'),
      webPreferences: { nodeIntegration: false, contextIsolation: true, session: ses }
    });
    meooLoginWin = child;
    let settled = false;
    let checking = false;
    let checkTimer = null;

    const finish = (ok, payload) => {
      if (settled) return;
      settled = true;
      if (checkTimer) clearInterval(checkTimer);
      try { child.removeAllListeners(); } catch (_) {}
      try { child.close(); } catch (_) {}
      meooLoginWin = null;
      if (ok) resolve(payload); else reject(new Error(payload && payload.message ? payload.message : '登录未完成'));
    };

    // 汇总 meoo.com cookie；按域保存一份，便于以后扩展子域接口。
    const persistSession = async () => {
      const all = await ses.cookies.get({});
      const relevant = all.filter((c) => /(^|\.)meoo\.com$/.test(c.domain || '') && c.value);
      const byDomain = {};
      for (const c of relevant) {
        const domain = (c.domain || '').replace(/^\./, '');
        (byDomain[domain] = byDomain[domain] || []).push(`${c.name}=${c.value}`);
      }
      const cookiesByDomain = {};
      for (const [domain, parts] of Object.entries(byDomain)) {
        cookiesByDomain[domain] = parts.join('; ');
      }
      const flat = relevant.map((c) => `${c.name}=${c.value}`).join('; ');
      if (!flat) return null;
      const sessData = { cookie: flat, cookiesByDomain };
      const result = await runGoWithInput(['meoo-web-save-cookie'], sessData);
      if (!result || result.ok === false) {
        throw new Error(result && result.error ? result.error : '保存登录态失败');
      }
      return result;
    };

    // 登录完成后阿里云会跳回 meoo.com（/aliyunLogin → /）。只有回到站内
    // 才尝试校验；Go 会读取 /api/v1/user/me 判断是否真的登录成功。
    checkTimer = setInterval(async () => {
      if (checking || settled) return;
      try {
        const url = child.webContents.getURL() || '';
        const onMeoo = /^https:\/\/meoo\.com\/(?:aliyunLogin(?:[?#]|$)|[?#]|$)/.test(url);
        if (!onMeoo) return;
        checking = true;
        const result = await persistSession();
        if (result && result.ok) {
          finish(true, {
            ok: true,
            user: result.user,
            granted: result.granted,
            amount: result.amount,
            credits: result.credits
          });
        }
      } catch (_) { /* 登录过程中校验失败属正常，继续等待用户完成登录 */ }
      finally { checking = false; }
    }, 1500);

    child.on('closed', () => {
      if (checkTimer) clearInterval(checkTimer);
      if (!settled) finish(false, { message: '登录窗口已关闭（未完成登录）' });
    });

    child.loadURL(START_URL).catch((err) => {
      finish(false, { message: '打开秒悟登录页失败：' + (err && err.message ? err.message : err) });
    });
  });
}

// loginWebSite 打开配置驱动的内嵌登录窗口，让用户完成手机号+验证码登录。
// 登录态（cookie）按域收集后交给 Go 的 web-session-save 命令落盘，
// 后续该站点的签到/积分读取同一份会话。B 类 web 平台统一走这里。
let webLoginWin = null;

function loginWebSite(site) {
  const cfg = WEB_SITES[site];
  if (!cfg) return Promise.reject(new Error('未知的登录站点: ' + site));
  return new Promise((resolve, reject) => {
    if (webLoginWin && !webLoginWin.isDestroyed()) {
      webLoginWin.focus();
      resolve({ ok: false, message: '登录窗口已打开' });
      return;
    }
    const ses = session.fromPartition('persist:web-' + site);
    useChromeUA(ses);
    const child = new BrowserWindow({
      width: 960, height: 700,
      title: cfg.title,
      icon: path.join(__dirname, 'assets', 'icon.png'),
      webPreferences: { nodeIntegration: false, contextIsolation: true, session: ses }
    });
    webLoginWin = child;
    let settled = false;
    let checking = false;
    let lastURL = '';
    let stableTicks = 0;

    const finish = (ok, payload) => {
      if (settled) return;
      settled = true;
      try { child.removeAllListeners(); } catch (_) {}
      try { child.close(); } catch (_) {}
      webLoginWin = null;
      if (ok) resolve(payload); else reject(new Error(payload && payload.message ? payload.message : '登录未完成'));
    };

    // 用户点「登录完成」时或 cookie 稳定后保存会话。这里采用轮询：
    // 一旦收集到目标域的 cookie 且 URL 连续多次不再跳转，认为登录完成。
    const persistSession = async (url) => {
      const all = await ses.cookies.get({});
      const byDomain = {};
      let flatParts = [];
      for (const c of all) {
        const dom = (c.domain || '').replace(/^\./, '');
        if (!c.value || !cfg.domains.some((d) => dom === d || dom.endsWith('.' + d))) continue;
        (byDomain[dom] = byDomain[dom] || []).push(`${c.name}=${c.value}`);
      }
      for (const [dom, parts] of Object.entries(byDomain)) flatParts = flatParts.concat(parts);

      // MiniMax 类站点登录态在 localStorage 而非 cookie：从页面读取指定键。
      let localStorage = null;
      if (cfg.localStorageKeys && cfg.localStorageKeys.length) {
        try {
          localStorage = await child.webContents.executeJavaScript(
            '(() => { const o = {}; ' +
            cfg.localStorageKeys.map((k) =>
              'try { const v = localStorage.getItem(' + JSON.stringify(k) + '); if (v) o[' + JSON.stringify(k) + '] = v; } catch (_) {}'
            ).join(' ') +
            ' return o; })()'
          );
        } catch (_) { localStorage = null; }
      }

      const hasCookie = flatParts.length > 0;
      const hasLS = localStorage && Object.keys(localStorage).length > 0;
      if (!hasCookie && !hasLS) return null;
      // 还停在登录页 = 一定还没登录成功（成功后会被 redirect_url 带到工作台）。
      // 这条必须排在 cookie 判定之前：登录页自身就会写入跟踪 cookie，
      // 只按 cookie 判断会在用户还没输完手机号时就误判「登录完成」并关掉窗口。
      if (cfg.loginPath && url.includes(cfg.loginPath)) return null;
      // 若配置了 sessionCookie，必须等到它出现才算登录完成，避免跟踪 cookie 误判。
      // checkCookie 是可选的备用令牌：任一出现即可（天翼同时下发 operToken 和
      // operationToken，不同登录路径出现的时机不同，只认一个会卡住窗口）。
      if (cfg.sessionCookie) {
        const tokenNames = [cfg.sessionCookie].concat(cfg.checkCookie ? [cfg.checkCookie] : []);
        const hasSession = all.some((c) => tokenNames.includes(c.name) && c.value);
        if (!hasSession) return null;
      }
      // 若配置了 localStorageToken（MiniMax），必须等真正的认证 token 出现才算登录成功。
      if (cfg.localStorageToken) {
        if (!localStorage || !localStorage[cfg.localStorageToken]) return null;
      }
      // 某些站点（MiniMax）需要多个 localStorage 键齐全：_token 只是访问令牌，
      // user_detail_agent 才带 uid。少一个保存下来也是「登录态不完整」，界面仍
      // 显示需要登录，所以必须等两者都出现才落盘。
      if (cfg.localStorageRequired) {
        if (!localStorage || cfg.localStorageRequired.some((k) => !localStorage[k])) return null;
      }
      return await runGoWithInput(['web-session-save'], {
        site,
        cookie: flatParts.join('; '),
        cookiesByDomain: Object.fromEntries(Object.entries(byDomain).map(([k, v]) => [k, v.join('; ')])),
        localStorage: localStorage || undefined
      });
    };

    const timer = setInterval(async () => {
      if (settled || checking) return;
      try {
        const url = child.webContents.getURL() || '';
        if (url === lastURL) stableTicks++; else { stableTicks = 0; lastURL = url; }
        if (stableTicks < 3) return; // 等页面稳定，避免跳转中途误判
        const result = await persistSession(url);
        if (result && result.ok) {
          clearInterval(timer);
          // 重新登录成功：清除该站点的过期提醒，并让界面横幅立即刷新。
          alertedSessions.delete(site);
          send('session-alert', { sessions: [], expired: [], relogged: site });
          finish(true, { ok: true, site, user: result.user, credits: result.credits });
          // 登录即领取：立刻跑一次该产品的签到，未到刷新时间则自动重试。
          setTimeout(() => { checkinAfterLogin(site); }, 600);
        }
      } catch (_) { /* 登录未完成属正常 */ }
    }, 1500);

    child.on('closed', () => {
      clearInterval(timer);
      if (!settled) finish(false, { message: '登录窗口已关闭（未完成登录）' });
    });
    child.loadURL(cfg.url).catch((err) => {
      finish(false, { message: '打开登录页失败：' + (err && err.message ? err.message : err) });
    });
  });
}

// ---------------------------------------------------------------- 华为滚动窗口重试
//
// 华为每日积分的领取是「24 小时滚动窗口」：从上次领取成功的时刻起，满 24 小时
// 才开放下一次。固定 08:00 / 17:00 的定时任务经常早于窗口开启，于是当天一直
// 显示「暂未到刷新时间」，等下一次定时已经是 9 小时后。
// 这里在检测到该状态后每 10 分钟静默重试一次（最多 2 小时），命中窗口立即领取，
// 静默模式不写入签到记录，避免刷屏。
const huaweiRetry = { timer: null, count: 0, max: 12 };

function scheduleHuaweiRetry() {
  if (huaweiRetry.timer || huaweiRetry.count >= huaweiRetry.max) return;
  huaweiRetry.count += 1;
  huaweiRetry.timer = setTimeout(async () => {
    huaweiRetry.timer = null;
    try {
      const data = await runGo(['checkin-one-json', '华为码道', 'quiet'], { timeout: 240000 });
      const r = (data && data.result) || {};
      if (r.status === 'success' || r.status === 'already') {
        huaweiRetry.count = 0;
        send('menu', 'refresh');
        send('toast', { type: 'success', text: `华为码道：${r.message || '已领取'}` });
        return;
      }
      if (/未到刷新时间/.test(r.message || '')) {
        scheduleHuaweiRetry();
      }
    } catch (_) {
      scheduleHuaweiRetry();
    }
  }, 10 * 60 * 1000);
}

// maybeScheduleHuaweiRetry 根据本轮签到结果决定是否开启滚动窗口重试。
function maybeScheduleHuaweiRetry(results) {
  const h = (results || []).find((r) => r && r.product === '华为码道');
  if (!h) return;
  if (h.status === 'inactive' && /未到刷新时间/.test(h.message || '')) {
    huaweiRetry.count = 0;
    scheduleHuaweiRetry();
  }
}

// ---------------------------------------------------------------- 登录后立即领取
//
// 用户手动完成网页登录后，当日积分往往还没领：旧实现在登录成功后只刷新界面，
// 要等下一次定时任务（08:00 / 17:00）才会领取。这里改为登录成功即触发该产品
// 的签到；若服务端返回「尚未到达权益刷新时间」（24 小时滚动窗口未到），
// 每 5 分钟自动重试，最多 6 次，用户无需再管。
const loginCheckinTimers = new Map();

async function checkinAfterLogin(site, attempt = 1) {
  const product = WEB_SITE_PRODUCTS[site];
  if (!product) return;
  if (loginCheckinTimers.has(site)) return; // 已有重试在排队
  try {
    const data = await runGo(['checkin-one-json', product], { timeout: 240000 });
    const r = (data && data.result) || {};
    if (r.status === 'success' || r.status === 'already') {
      send('menu', 'refresh');
      send('toast', { type: 'success', text: `${product}：${r.message || '已领取'}` });
      return;
    }
    const notReady = /未到刷新时间/.test(r.message || '');
    if (notReady && product === '华为码道') maybeScheduleHuaweiRetry([{ product, status: 'inactive', message: r.message }]);
    if (notReady && attempt <= 6) {
      send('toast', { type: 'info', text: `${product}：${r.message}（${attempt * 5} 分钟后自动重试）` });
      const timer = setTimeout(() => {
        loginCheckinTimers.delete(site);
        checkinAfterLogin(site, attempt + 1);
      }, 5 * 60 * 1000);
      loginCheckinTimers.set(site, timer);
      return;
    }
    if (r.message) send('toast', { type: 'info', text: `${product}：${r.message}` });
    send('menu', 'refresh');
  } catch (_) {
    // 领取失败不阻断登录流程；下一次定时任务会兜底。
  }
}

// runGoWithInput 调 Go 子命令，把 obj 作为 JSON 写到 stdin。
function runGoWithInput(args, obj) {
  return new Promise((resolve, reject) => {
    let child;
    try {
      child = spawn(goBinary(), args, { windowsHide: true });
    } catch (err) { reject(err); return; }
    let out = '', errBuf = '';
    const timer = setTimeout(() => { try { child.kill(); } catch (_) {} reject(new Error('操作超时')); }, 60000);
    child.stdout.on('data', (d) => { out += d.toString(); });
    child.stderr.on('data', (d) => { errBuf += d.toString(); });
    child.on('error', (e) => { clearTimeout(timer); reject(e); });
    child.on('close', (code) => {
      clearTimeout(timer);
      const text = out.trim();
      if (text) {
        try { resolve(JSON.parse(text)); return; } catch (_) {}
      }
      if (code === 0) resolve({ ok: true, output: text });
      else reject(new Error(errBuf.trim() || text || `退出码 ${code}`));
    });
    child.stdin.on('error', () => {});
    child.stdin.write(JSON.stringify(obj));
    child.stdin.end();
  });
}

// ---------------------------------------------------------------- 每日定时

// ---------------------------------------------------------------- 成长中心巡检

let growthTimer = null;
let growthBusy = false;

// runGrowthCycle 执行一轮成长中心（领旅行礼物 → 领任务 → 补登 → 兑换 → 抽奖 → 派 Buddy）。
// 旅行时长在 1~4 小时之间随机，每小时扫一次就能在 Buddy 回来后立刻领奖并继续出发。
async function runGrowthCycle({ silent = true } = {}) {
  if (growthBusy) return null;
  growthBusy = true;
  try {
    const data = await runGo(['growth-json'], { timeout: 300000 });
    const g = (data && data.growth) || data;
    const report = (g && g.report) || '';
    if (!silent) {
      send('toast', { type: 'error', text: g && g.error ? g.error : '成长中心：' + report });
    }
    // 领到了旅行礼物就提醒一句（这是用户最关心的一步）。
    if (/领旅行礼物/.test(report)) {
      const m = report.match(/领旅行礼物 \+(\d+)/);
      const credit = m ? m[1] : '';
      if (Notification.isSupported()) {
        new Notification({
          title: 'Buddy 旅行回来了',
          body: credit ? `已领取旅行礼物 +${credit} 积分，继续出发` : '已领取旅行礼物，继续出发'
        }).show();
      }
      refreshTrayMenu(`旅行礼物已领取${credit ? ' +' + credit : ''}`);
    }
    send('menu', 'refresh');
    return g;
  } catch (err) {
    if (!silent) send('toast', { type: 'error', text: '成长中心失败：' + (err && err.message ? err.message : err) });
    return null;
  } finally {
    growthBusy = false;
  }
}

// startGrowthWatch 每小时巡检一次成长中心（对齐整点）。
function startGrowthWatch(minutes) {
  const period = Math.max(1, Number(minutes) || 60);
  const tick = () => {
    const now = new Date();
    let delay, when;
    if (period >= 60) {
      // 默认每小时：对齐整点（错开 5 秒，避开整点的请求高峰）。
      const next = new Date(now);
      next.setHours(now.getHours() + 1, 0, 5, 0);
      delay = Math.max(next - now, 60 * 1000);
      when = next;
    } else {
      // 自定义较短间隔：直接按间隔走。
      delay = period * 60 * 1000;
      when = new Date(now.getTime() + delay);
    }
    growthTimer = setTimeout(async () => {
      await runGrowthCycle({ silent: true });
      tick();
    }, delay);
    console.log(`[growth] 下次巡检：${when.toLocaleString()}`);
  };
  tick();
}

// ---------------------------------------------------------------- 会话健康巡检

// alertedSessions 记录已提醒过的失效站点，避免每小时重复弹通知骚扰用户。
// 会话恢复（用户重新登录）后会移除，下次再失效仍会提醒。
const alertedSessions = new Set();

// checkSessionHealth 巡检所有 web 会话，失效时推给界面横幅 + 托盘通知。
// isStartup=true 时也会跑（启动时就能发现过期），false 用于定时巡检。
// ---------------------------------------------------------------- Web 会话静默续期
//
// 华为云（以及同类 SSO 站点）的业务会话 Cookie 是「会话级」的：Chromium 关闭时
// 不落盘，只保留长效 SSO Cookie（例：cbc-sid 有效期到 2027 年）。因此隔一段时间
// 再打开软件，保存下来的业务会话已在服务端过期，界面就显示「登录已过期」。
//
// 解决办法：用同一个登录分区（persist:web-<site>）在后台静默加载站点首页，让站点
// 自己的 SSO 逻辑用长效 Cookie 换发新的业务会话，再把新 Cookie 落盘。整个过程不弹窗。
const SILENT_REFRESH_SITES = {
  huawei: {
    url: 'https://devcloud.cn-north-4.huaweicloud.com/chat/home',
    domains: ['huaweicloud.com'],
    // 分 3 次探测，每次间隔 4 秒（SPA 的 SSO 跳转 + 首屏请求通常 3~8 秒完成）
    stepMs: 4000
  }
};

// silentRefreshAt 记录上次尝试时间，避免频繁触发。
const silentRefreshAt = new Map();
// silentRefreshing 防止同一站点并发续期。
const silentRefreshing = new Set();

// persistSessionFrom 从指定分区抓取 Cookie 并交给 Go 校验+落盘。
async function persistSessionFrom(ses, site, domains) {
  const all = await ses.cookies.get({});
  const byDomain = {};
  let flatParts = [];
  for (const c of all) {
    const dom = (c.domain || '').replace(/^\./, '');
    if (!c.value || !domains.some((d) => dom === d || dom.endsWith('.' + d))) continue;
    (byDomain[dom] = byDomain[dom] || []).push(`${c.name}=${c.value}`);
  }
  for (const parts of Object.values(byDomain)) flatParts = flatParts.concat(parts);
  if (!flatParts.length) return false;
  const result = await runGoWithInput(['web-session-save'], {
    site,
    cookie: flatParts.join('; '),
    cookiesByDomain: Object.fromEntries(Object.entries(byDomain).map(([k, v]) => [k, v.join('; ')]))
  });
  return !!(result && result.ok);
}

// restoreSessionCookies 把已保存的 Cookie 回灌到登录分区。
//
// 华为等站点的业务会话 Cookie 是会话级的，Chromium 关闭后不落盘；下次启动时
// 分区里是空的，站点无法在后台续期。回灌后，只要服务端会话仍在有效期内，
// 后台静默加载就能把它续上，用户就不会再看到「一打开就过期」。
async function restoreSessionCookies(ses, site) {
  try {
    const file = path.join(dataDir(), 'web_' + site + '.json');
    if (!fs.existsSync(file)) return 0;
    const sess = JSON.parse(fs.readFileSync(file, 'utf8'));
    const byDomain = sess.cookiesByDomain || {};
    let n = 0;
    for (const [domain, str] of Object.entries(byDomain)) {
      const url = 'https://' + domain.replace(/^\./, '') + '/';
      for (const part of String(str).split(';')) {
        const idx = part.indexOf('=');
        if (idx <= 0) continue;
        const name = part.slice(0, idx).trim();
        const value = part.slice(idx + 1).trim();
        if (!name) continue;
        try {
          await ses.cookies.set({ url, name, value, path: '/', secure: true });
          n++;
        } catch (_) { /* 单条失败不影响其它 Cookie */ }
      }
    }
    return n;
  } catch (_) { return 0; }
}

// refreshWebSessionSilently 在隐藏窗口里重启站点会话；成功返回 true。
async function refreshWebSessionSilently(site) {
  const cfg = SILENT_REFRESH_SITES[site];
  if (!cfg) return false;
  const now = Date.now();
  if (silentRefreshing.has(site)) return false;
  if (now - (silentRefreshAt.get(site) || 0) < 120000) return false;
  silentRefreshing.add(site);
  silentRefreshAt.set(site, now);

  const ses = session.fromPartition('persist:web-' + site);
  useChromeUA(ses);
  let child = null;
  try {
    // 先把磁盘里的 Cookie 回灌到分区（会话级 Cookie 上次退出时已丢失）。
    const restored = await restoreSessionCookies(ses, site);
    if (restored) console.log(`[session] ${site} 回灌 ${restored} 条 Cookie`);

    child = new BrowserWindow({
      show: false,
      width: 1024,
      height: 720,
      webPreferences: { nodeIntegration: false, contextIsolation: true, session: ses }
    });
    child.loadURL(cfg.url).catch(() => {});
    for (let i = 0; i < 3; i++) {
      await new Promise((r) => setTimeout(r, cfg.stepMs));
      try {
        if (await persistSessionFrom(ses, site, cfg.domains)) {
          console.log(`[session] ${site} 静默续期成功`);
          return true;
        }
      } catch (_) { /* 站点尚未完成 SSO 跳转，继续等下一次探测 */ }
    }
    console.log(`[session] ${site} 静默续期未成功（可能需要手动登录）`);
    return false;
  } catch (err) {
    console.log(`[session] ${site} 静默续期异常：${err && err.message ? err.message : err}`);
    return false;
  } finally {
    try { if (child) child.destroy(); } catch (_) {}
    silentRefreshing.delete(site);
  }
}

// trySilentRefreshFor 对巡检判定过期的站点尝试静默续期；成功则清理过期提醒。
async function trySilentRefreshFor(sessions) {
  const refreshed = [];
  for (const s of sessions || []) {
    // 有效时也续一次：站点侧是滑动过期，定时续期能延长会话寿命，
    // 避免「今天用过、明天打开就过期」。
    if (!s || s.state === 'absent' || !SILENT_REFRESH_SITES[s.site]) continue;
    if (!hasWebSession(s.site)) continue;
    if (await refreshWebSessionSilently(s.site)) {
      alertedSessions.delete(s.site);
      refreshed.push(s.site);
    }
  }
  if (refreshed.length) {
    send('session-alert', { sessions: [], expired: [], relogged: refreshed[0] });
    send('toast', { type: 'success', text: '登录会话已自动续期，无需重新登录' });
  }
  return refreshed;
}

async function checkSessionHealth({ notify = true } = {}) {
  try {
    const data = await runGo(['session-health-json'], { timeout: 90000 });
    let sessions = (data && data.sessions) || [];
    let expired = sessions.filter((s) => s && s.state === 'expired');

    // 先尝试静默续期（华为等 SSO 站点）：既用于「已过期」的抢救，
    // 也用于「有效」会话的定期续期，延长滑动过期窗口。
    {
      const refreshed = await trySilentRefreshFor(sessions);
      if (refreshed.length) {
        const again = await runGo(['session-health-json'], { timeout: 90000 });
        sessions = (again && again.sessions) || sessions;
        expired = sessions.filter((s) => s && s.state === 'expired');
      }
    }

    // 始终推送全量健康状态，界面据此显示/隐藏横幅。
    send('session-alert', { sessions, expired });
    if (!notify || expired.length === 0) return;
    for (const s of expired) {
      if (alertedSessions.has(s.site)) continue;
      alertedSessions.add(s.site);
      if (Notification.isSupported()) {
        new Notification({
          title: `${s.product} 登录已过期`,
          body: `${s.message}。重新登录后会自动补签当天积分。`
        }).show();
      }
    }
    refreshTrayMenu(`有 ${expired.length} 个平台登录已过期`);
  } catch (_) { /* 巡检失败不影响主流程，下次再试 */ }
}

let sessionTimer = null;

// startSessionWatch 每小时巡检一次 web 会话（与成长中心同频，错开 20 秒）。
function startSessionWatch(minutes) {
  const period = Math.max(1, Number(minutes) || 60);
  const tick = () => {
    const now = new Date();
    let delay, when;
    if (period >= 60) {
      const next = new Date(now);
      next.setHours(now.getHours() + 1, 0, 20, 0);
      delay = Math.max(next - now, 60 * 1000);
      when = next;
    } else {
      delay = period * 60 * 1000;
      when = new Date(now.getTime() + delay);
    }
    sessionTimer = setTimeout(async () => {
      await checkSessionHealth({ notify: true });
      tick();
    }, delay);
    console.log(`[session] 下次巡检：${when.toLocaleString()}`);
  };
  // 启动后先查一次（不弹通知，只更新界面横幅），随后按周期巡检。
  checkSessionHealth({ notify: false });
  tick();
}

// ---------------------------------------------------------------- 积分到期巡检

// alertedExpiries 按「平台 + 日期」去重：同一批积分当天只弹一次通知。
const alertedExpiries = new Set();

// checkExpiry 把即将到期的积分推给界面横幅；urgent 的额外弹一次系统通知。
async function checkExpiry({ notify = true } = {}) {
  try {
    const data = await runGo(['expiry-json'], { timeout: 60000 });
    const products = (data && data.products) || [];
    send('expiry-alert', { products });
    if (!notify) return;
    const d = new Date();
    const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    for (const e of products) {
      if (!e || e.status !== 'urgent' || !e.product) continue;
      const key = `${e.product}|${today}|${e.expireAt || ''}`;
      if (alertedExpiries.has(key)) continue;
      alertedExpiries.add(key);
      if (Notification.isSupported()) {
        new Notification({
          title: `${e.product} 积分即将过期`,
          body: `${e.expireAt} 到期（${e.countdown}），请及时使用，过期清零。`
        }).show();
      }
    }
    // 只保留今天的去重记录，避免集合无限增长。
    for (const key of alertedExpiries) {
      if (!key.includes(`|${today}|`)) alertedExpiries.delete(key);
    }
  } catch (_) { /* 巡检失败不影响主流程 */ }
}

let expiryTimer = null;

// startExpiryWatch 每小时巡检一次积分有效期（与会话巡检错开 40 秒）。
function startExpiryWatch(minutes) {
  const period = Math.max(1, Number(minutes) || 60);
  const tick = () => {
    const now = new Date();
    let delay, when;
    if (period >= 60) {
      const next = new Date(now);
      next.setHours(now.getHours() + 1, 0, 40, 0);
      delay = Math.max(next - now, 60 * 1000);
      when = next;
    } else {
      delay = period * 60 * 1000;
      when = new Date(now.getTime() + delay);
    }
    expiryTimer = setTimeout(async () => {
      await checkExpiry({ notify: true });
      tick();
    }, delay);
    console.log(`[expiry] 下次巡检：${when.toLocaleString()}`);
  };
  // 启动后先查一次（不弹通知，只更新横幅）。
  checkExpiry({ notify: false });
  tick();
}

// ---------------------------------------------------------------- 每日任务巡检

// alertedTasks 按「平台 + 日期」去重：同一天的任务提醒只弹一次系统通知。
const alertedTasks = new Set();

// checkDailyTask 把智谱未完成的每日任务推给界面横幅，未完成时在早上弹一次通知。
async function checkDailyTask({ notify = true } = {}) {
  try {
    const status = await runGo(['task-center-json'], { timeout: 120000 });
    send('task-alert', status);
    if (!notify || !status || status.error) return;
    const pending = status.pending || [];
    if (!pending.length) return;
    const d = new Date();
    const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    const key = `${status.product}|${today}`;
    if (alertedTasks.has(key)) return;
    // 只在 8 点之后提醒，避免凌晨刚刷新就打扰。
    if (d.getHours() < 8) return;
    alertedTasks.add(key);
    if (Notification.isSupported()) {
      const names = pending.map((t) => t.title).join('、');
      const points = pending.reduce((sum, t) => sum + (Number(t.points) || 0), 0);
      new Notification({
        title: `${status.product} 今日任务未完成`,
        body: `${names}${points > 0 ? `，共可领 ${points} 积分` : ''}。今天去做一下吧。`
      }).show();
    }
    for (const k of alertedTasks) if (!k.endsWith(`|${today}`)) alertedTasks.delete(k);
  } catch (_) { /* 巡检失败不影响主流程 */ }
}

let taskTimer = null;

// startTaskWatch 每小时巡检一次每日任务（与有效期巡检错开 20 秒）。
function startTaskWatch(minutes) {
  const period = Math.max(1, Number(minutes) || 60);
  const tick = () => {
    const now = new Date();
    let delay, when;
    if (period >= 60) {
      const next = new Date(now);
      next.setHours(now.getHours() + 1, 0, 20, 0);
      delay = Math.max(next - now, 60 * 1000);
      when = next;
    } else {
      delay = period * 60 * 1000;
      when = new Date(now.getTime() + delay);
    }
    taskTimer = setTimeout(async () => {
      await checkDailyTask({ notify: true });
      tick();
    }, delay);
    console.log(`[task] 下次巡检：${when.toLocaleString()}`);
  };
  checkDailyTask({ notify: false });
  tick();
}

// ---------------------------------------------------------------- 启动自动执行

// runAutoStartup 启动后自动跑一轮：签到 + 成长中心（旅行礼物/任务/补登/兑换/抽奖）。
//
// 界面上的「立即签到」「一键领取」是**手动补做**用的；日常不需要点 ——
// 软件打开就会自己跑。
async function runAutoStartup() {
  send('auto-status', { state: 'running', text: '正在自动签到，并领取成长中心奖励…' });
  try {
    // checkin-json 内部会顺带跑一轮成长中心（签到成功后串联）。
    const data = await runGo(['checkin-json'], { timeout: 300000 });
    const results = (data && data.results) || [];
    const ok = results.filter((r) => r.status === 'success' || r.status === 'already').length;
    // 失败 / 需登录的平台：本轮先跳过，集中提示由用户手动签到或登录，不反复重试。
    const pending = results.filter((r) => r.status === 'error' || r.needsAttention);
    const pendingCount = pending.length;
    const at = new Date().toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
    const pendingNames = pending.map((r) => r.product).filter(Boolean).join('、');
    send('menu', 'refresh');
    if (pendingCount > 0) {
      send('auto-status', { state: 'warn', text: `自动签到完成（${at}）· 成功 ${ok} 项，${pendingCount} 项待手动处理${pendingNames ? `（${pendingNames}）` : ''}`, results });
    } else {
      send('auto-status', { state: 'done', text: `已自动完成签到与成长中心领取（${at}）· 共 ${ok} 项`, results });
    }
    refreshTrayMenu(`上次自动：成功 ${ok}${pendingCount ? ` / 待手动 ${pendingCount}` : ''}`);
    // 华为 24 小时滚动窗口：未到时间则每 10 分钟静默重试。
    maybeScheduleHuaweiRetry(results);
    if (Notification.isSupported()) {
      new Notification({
        title: 'AI 签到完成',
        body: pendingCount > 0 ? `成功 ${ok} 项，${pendingCount} 项需手动签到/登录${pendingNames ? `：${pendingNames}` : ''}` : `已自动完成，共 ${ok} 项`
      }).show();
    }
  } catch (err) {
    const msg = err && err.message ? err.message : String(err);
    send('auto-status', { state: 'error', text: '自动签到失败：' + msg });
  }
}

let scheduleTimer = null;

// startScheduler 每天在配置的时间执行签到：早上 + 傍晚两个时段。
// 傍晚时段若当天已签到（由 Go 的 checkin-slot-json 依据 checkin_daily.json
// 判断）会自动跳过，避免重复领取。结果必须通过 auto-status 带上 results
// 推给渲染进程，否则「最近一次签到」会一直停在启动时间。
function startScheduler(cfg) {
  if (!cfg || !cfg.scheduleEnabled) return;

  // 构造当天的时段列表：{slot, hour, minute}
  const slots = [];
  if (cfg.scheduleEnabled) {
    slots.push({ slot: 'morning', hour: cfg.scheduleHour || 9, minute: cfg.scheduleMinute || 0 });
  }
  if (cfg.scheduleEveningEnabled !== false) {
    slots.push({ slot: 'evening', hour: cfg.scheduleEveningHour || 17, minute: cfg.scheduleEveningMinute || 0 });
  }
  if (!slots.length) return;

  // 计算下一个要执行的时段（今天尚未到来则今天，否则顺延到明天第一个）。
  const nextRun = () => {
    const now = new Date();
    const candidates = slots.map((s) => {
      const d = new Date(now);
      d.setHours(s.hour, s.minute, 0, 0);
      if (d <= now) d.setDate(d.getDate() + 1);
      return { ...s, when: d };
    });
    candidates.sort((a, b) => a.when - b.when);
    return candidates[0];
  };

  const tick = () => {
    const next = nextRun();
    const delay = Math.max(next.when - new Date(), 1000);
    scheduleTimer = setTimeout(async () => {
      try {
        // 交给 Go 判断是否需要跳过（傍晚已签到则跳过），并返回归一化结果。
        const data = await runGo(['checkin-slot-json', next.slot], { timeout: 300000 });
        const results = (data && data.results) || [];
        const ok = results.filter((r) => r.status === 'success' || r.status === 'already').length;
        // 失败 / 需登录的平台本轮先跳过，集中提示由用户手动处理。
        const pending = results.filter((r) => r.status === 'error' || r.needsAttention);
        const pendingNames = pending.map((r) => r.product).filter(Boolean).join('、');
        const skipped = !!(data && data.skipped);
        let summary;
        if (data && data.summary) {
          summary = data.summary;
        } else {
          summary = `成功 ${ok}` + (pending.length ? `，${pending.length} 项待手动处理` : '');
        }
        // 用统一的「待手动处理」措辞替代 Go 侧的「失败」，并列出平台名。
        const finalSummary = !skipped && pending.length
          ? `成功 ${ok} 项，${pending.length} 项待手动处理${pendingNames ? `（${pendingNames}）` : ''}`
          : summary;
        const state = skipped || pending.length === 0 ? 'done' : 'warn';
        // 关键：把 results 一起推送，界面「最近一次签到」才会更新。
        send('auto-status', { state, text: `${finalSummary}（${next.slot === 'morning' ? '早上' : '晚上'} ${next.when.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })}）`, results });
        send('menu', 'refresh');
        refreshTrayMenu(`上次定时：${finalSummary}`);
        if (Notification.isSupported()) {
          new Notification({ title: skipped ? 'AI 签到 · 今日已完成' : 'AI 签到完成', body: finalSummary }).show();
        }
      } catch (err) {
        refreshTrayMenu('上次定时签到失败');
      } finally {
        tick();
      }
    }, delay);
  };
  tick();
}

// ------------------------------------------------------------------ 生命周期

const gotLock = app.requestSingleInstanceLock();
if (!gotLock) {
  app.quit();
} else {
  app.on('second-instance', showWindow);

  app.whenReady().then(() => {
    createWindow();
    createTray();

    // 启动 5 秒后自动签到 + 领取成长中心（界面的按钮只是手动补做）。
    setTimeout(() => runAutoStartup(), 5000);

    // 启动时静默续期一次已登录过的 SSO 站点：华为的业务会话不落盘，
    // 重开软件后往往是过期状态，这里用长效 SSO Cookie 自动换发。
    setTimeout(async () => {
      const sites = Object.keys(SILENT_REFRESH_SITES).filter((s) => hasWebSession(s));
      for (const s of sites) {
        if (await refreshWebSessionSilently(s)) {
          send('session-alert', { sessions: [], expired: [], relogged: s });
        }
      }
    }, 3000);

    runGo(['config-json'])
      .then((cfg) => {
        startScheduler(cfg);
        // 每小时巡检成长中心：Buddy 旅行回来就能领奖并继续出发。
        if (cfg && cfg.growthWatchMinutes !== 0) {
          startGrowthWatch(cfg.growthWatchMinutes);
        }
        // 每小时巡检 web 会话：登录过期时提前提醒，避免定时签到时才失败。
        startSessionWatch(cfg && cfg.growthWatchMinutes ? cfg.growthWatchMinutes : 60);
        // 每小时巡检积分有效期：24 小时内到期时弹通知，界面常驻横幅。
        startExpiryWatch(cfg && cfg.growthWatchMinutes ? cfg.growthWatchMinutes : 60);
        // 每小时巡检智谱每日任务：未完成时显示横幅，早上弹一次系统通知。
        startTaskWatch(cfg && cfg.growthWatchMinutes ? cfg.growthWatchMinutes : 60);
      })
      .catch(() => { /* 没有配置就跳过定时 */ });

    app.on('activate', () => {
      if (BrowserWindow.getAllWindows().length === 0) createWindow();
      else showWindow();
    });
  });

  app.on('window-all-closed', () => {
    if (process.platform !== 'darwin') app.quit();
  });

  app.on('before-quit', () => { quitting = true; });
}
