// AI 签到 · 渲染进程
const $ = (id) => document.getElementById(id);

const state = {
  products: [],
  selected: 0,
  lastResults: [],
  expiries: [],
  creditDetails: {},
  creditTab: 'overview',
  creditPage: 1,
  taskStatus: null,
  busy: false,
  officialUrl: '', // 当前平台官网下载入口（桌面客户端平台），由主进程交给默认浏览器打开
  guestMode: false, // 访客演示：把全部平台伪装成未登录，供分享者预览全新用户的初始状态
  anyLoggedIn: false // 是否有任一平台已登录（决定访客预览入口是否显示）
};

// 需要「web 登录拿 cookie」的产品 -> 站点 id（与桌面 web-sites.js 对应）。
const WEB_LOGIN_SITES = {
  'MiniMax Code': 'minimax',
  'WorkBuddy/CodeBuddy': 'workbuddy',
  'Trae CN': 'trae',
  '讯飞星辰 AStudio': 'astudio',
  '魔搭 ModelScope': 'modelscope',
  'WPS 灵犀': 'lingxi',
  '商汤小浣熊': 'raccoon',
  '华为码道': 'huawei',
  '豆包': 'doubao',
  '天翼 AI': 'teleagent'
};

// 是否需要重新登录（未登录 / 最近签到明确报登录态失效）。
function webSiteOf(p) { return p ? WEB_LOGIN_SITES[p.name] : null; }

// LOGIN_GUIDE 是每个平台的登录途径，用于「使用帮助」页。
// 分三类：web（软件内打开网页，手机号+验证码）、qr（软件内打开浏览器扫码）、
// client（需先在本机安装并登录对应桌面客户端，本软件读取其本地会话）。
// 与 Go 侧 adapter 的凭据来源一一对应，改动登录逻辑时须同步这里。
const LOGIN_GUIDE = [
  { group: 'web',  name: '魔搭 ModelScope', how: '在软件里点「登录领积分」，登录魔搭账号', note: '需要已完成实名认证；手机号+验证码' },
  { group: 'web',  name: 'WPS 灵犀',        how: '在软件里点「登录领积分」，用手机号 / WPS 账号登录', note: '登录页在 lingxi.wps.cn' },
  { group: 'web',  name: '商汤小浣熊',      how: '在软件里点「登录领积分」，用手机号+验证码登录', note: '登录后每天自动领取积分' },
  { group: 'web',  name: '华为码道',        how: '在软件里点「登录领积分」，用华为云账号登录', note: '华为云统一登录，手机号+验证码' },
  { group: 'web',  name: '秒悟 Meoo',       how: '在软件里点「打开网页登录」，用阿里云账号 / 手机号登录', note: '每日首次登录自动到账积分' },
  { group: 'web',  name: 'Qoder CN',        how: '在软件里点「重新登录」，输入手机号+验证码', note: '也可登录 Qoder 桌面客户端' },
  { group: 'qr',   name: '智谱清言',        how: '在软件里点「扫码登录」，用微信扫描网页上的二维码', note: '若已登录智谱桌面客户端，可直接读取' },
  { group: 'web',    name: 'WorkBuddy/CodeBuddy', how: '在软件里点「登录领积分」，用微信扫码或手机号登录官网', note: '网页登录即可，不依赖客户端本地登录态；官网下载按钮仍可用', official: 'https://www.workbuddy.cn/' },
  { group: 'web',    name: 'MiniMax Code',  how: '在软件里点「登录领积分」，用手机号+验证码登录网页端', note: '网页登录即可，不依赖客户端；官网下载按钮仍可用', official: 'https://agent.minimax.io/download' },
  { group: 'web',    name: '讯飞星辰 AStudio', how: '在软件里点「登录领积分」，用手机号登录 AStudio 网页端', note: '网页端登录即可；没有网页会话时自动回退客户端本地会话', official: 'https://agent.xfyun.cn/studio-download' },
  { group: 'client', name: '百度搭子 DuMate', how: '先在本机安装并登录百度搭子客户端', note: '本软件自动读取加密 cookie', official: 'https://www.dumate.cn/' },
  { group: 'web',  name: 'Trae CN',         how: '在软件里点「登录领积分」，用手机号或扫码登录 Trae 网页端', note: '网页端登录即可，不再依赖客户端本地登录态', official: 'https://www.trae.cn/ide/download' },
  { group: 'web',  name: '豆包',            how: '在软件里点「登录领积分」，用手机号+验证码或扫码登录豆包个人版', note: '仅个人版有每日签到；工作版/飞书企业号无签到', official: 'https://www.doubao.com/' },
  { group: 'web',  name: '天翼 AI',         how: '在软件里点「登录领积分」，用手机号+验证码或扫码登录天翼 AI', note: '中国电信 TeleAgent；每日在积分福利社领活动积分', official: 'https://agent.teleai.com.cn/teleagent' },
];

// officialOf 返回当前平台的官方下载/官网地址（仅桌面客户端平台配置）。
function officialOf(name) {
  const item = LOGIN_GUIDE.find((g) => g.name === name && g.official);
  return item ? item.official : '';
}

const LOGIN_GROUP_META = {
  web:    { title: '一、软件内打开网页登录', desc: '点对应平台详情里的登录按钮，在弹出窗口用微信扫码或手机号 + 验证码完成登录，登录一次即可。' },
  qr:     { title: '二、软件内扫码登录',     desc: '点登录按钮后用微信扫码；桌面客户端已登录时也可直接读取。' },
  client: { title: '三、需先安装桌面客户端', desc: '这些平台没有网页登录入口，请先在自己电脑安装并登录对应客户端，本软件会自动读取它的登录态。' }
};

// ---------------------------------------------------------------- 工具

function toast(message, isError = false) {
  const el = $('toast');
  $('toastText').textContent = message;
  el.classList.toggle('toast--error', isError);
  el.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => { el.hidden = true; }, 3200);
}

function initialOf(name) {
  if (!name) return '·';
  const c = name.trim()[0];
  return c ? c.toUpperCase() : '·';
}

function metaOf(product) {
  if (product.loggedIn) {
    const a = product.account || {};
    if (a.name) return a.name;
    if (a.email) return a.email;
    if (a.phone) return a.phone;
    if (a.uid) return a.uid.slice(0, 12);
    return '已登录';
  }
  if (product.action) return '需要扫码登录';
  if (product.state === '需配置') return '需要登录';
  return '未登录';
}

function statusClass(product) {
  if (product.loggedIn) return 'product__dot--on';
  if (product.action || product.state === '需配置') return 'product__dot--warn';
  return '';
}

function badgeClass(product) {
  if (product.loggedIn) return 'badge badge--on';
  if (product.action || product.state === '需配置') return 'badge badge--warn';
  return 'badge';
}

// statusLabel 把内部状态码翻译成人话。
function statusLabel(status) {
  switch (status) {
    case 'success': return '成功';
    case 'already': return '已签到';
    case 'skipped': return '跳过';
    case 'inactive': return '无活动';
    case 'error': return '失败';
    default: return status || '';
  }
}

// tagModifier 把状态映射成标签的配色修饰类。
function tagModifier(status) {
  switch (status) {
    case 'success': return 'tag--ok';
    case 'already': return 'tag--ok';
    case 'skipped': return 'tag--warn';
    case 'error': return 'tag--err';
    default: return '';
  }
}

function resultTagClass(status) {
  return 'result-row__tag ' + tagModifier(status);
}

// historyDateOf 把历史记录的日期+时间格式化成 "MM-DD HH:mm"。
// 今天的记录只显示时间，更早的显示日期，方便一眼看出连续签到了几天。
function historyDateOf(entry) {
  const d = String(entry.date || '');
  const t = String(entry.time || '');
  const md = d.length >= 10 ? d.slice(5) : d;
  if (!t) return md;
  return md + ' ' + t;
}

// historyRowsFor 返回某个平台要展示的签到记录（最多 7 条，新的在前）。
// 优先用 Go 侧落盘的历史；历史还没有时（例如刚装好还没签过）退回本次
// 会话内存里的结果，保证面板不空着。
function historyRowsFor(p) {
  const history = Array.isArray(p.history) ? p.history : [];
  if (history.length) return history.slice(0, 7);

  const now = new Date();
  const p2 = (n) => String(n).padStart(2, '0');
  const today = `${now.getFullYear()}-${p2(now.getMonth() + 1)}-${p2(now.getDate())}`;
  return state.lastResults
    .filter((r) => r && r.product === p.name)
    .map((r) => ({
      date: today,
      time: String(r.time || '').slice(11, 16),
      status: r.status,
      points: r.points,
      message: r.message
    }));
}

// sessionExpired 判断某产品最近一次签到是否明确报告登录态失效。
// 适配器的 needsAttention 只在 cookie/token 失效、认证失败时置位，
// 正好作为「需要重新登录」的信号；普通的网络/活动为空不触发。
function sessionExpired(name) {
  return state.lastResults.some((r) => r && r.product === name && r.needsAttention === true);
}

// needsRelogin 决定是否展示重新登录入口：只有未登录，或最近签到确认
// 登录态失效时才展示。已登录且签到正常的产品不展示，避免来回登录
// 被站点风控判定为异常。
function needsRelogin(p) {
  if (!p) return false;
  if (!p.loggedIn || p.state !== '已登录') return true;
  return sessionExpired(p.name);
}

// supportsInAppLogin 判断平台能否在软件内完成登录/重新登录。
// 纯客户端平台（如百度搭子）只能在外部客户端登录，按钮改为查看登录说明。
function supportsInAppLogin(p) {
  if (!p) return false;
  return !!webSiteOf(p) || /秒悟|Meoo/i.test(p.name) || /Qoder/i.test(p.name) || /智谱/.test(p.name);
}

// loginLabel 是左下角按钮的统一文案：
// 已登录一律「重新登录」；未登录按入口区分，避免「已登录却显示扫码登录」。
function loginLabel(p) {
  if (!p) return '登录';
  if (p.loggedIn && p.state === '已登录') return '重新登录';
  if (webSiteOf(p)) return '登录领积分';
  if (/秒悟|Meoo/i.test(p.name)) return '打开网页登录';
  if (/Qoder/i.test(p.name)) return '网页登录';
  if (/智谱/.test(p.name)) return '扫码登录';
  return '查看登录说明';
}

// ---------------------------------------------------------------- 使用帮助

// renderHelp 按登录途径分组渲染 12 个平台的登录指引。
function renderHelp() {
  const body = $('helpBody');
  if (!body) return;
  body.innerHTML = '';
  ['web', 'qr', 'client'].forEach((group) => {
    const items = LOGIN_GUIDE.filter((g) => g.group === group);
    if (!items.length) return;
    const meta = LOGIN_GROUP_META[group];
    const sec = document.createElement('section');
    sec.className = 'help__group';
    const head = document.createElement('div');
    head.className = 'help__group-head';
    head.innerHTML = '<h4 class="help__group-title"></h4><p class="help__group-desc"></p>';
    head.querySelector('.help__group-title').textContent = meta.title;
    head.querySelector('.help__group-desc').textContent = meta.desc;
    sec.appendChild(head);

    const list = document.createElement('div');
    list.className = 'help__list';
    items.forEach((it) => {
      const row = document.createElement('div');
      row.className = 'help__row';
      row.innerHTML = `
        <div class="help__row-top">
          <span class="help__name"></span>
          <span class="help__tag help__tag--${group}"></span>
        </div>
        <div class="help__how"></div>
        <div class="help__note"></div>`;
      row.querySelector('.help__name').textContent = it.name;
      row.querySelector('.help__tag').textContent = group === 'web' ? '网页登录' : group === 'qr' ? '扫码登录' : '客户端登录';
      row.querySelector('.help__how').textContent = it.how;
      row.querySelector('.help__note').textContent = it.note;
      if (it.official) {
        const link = document.createElement('button');
        link.type = 'button';
        link.className = 'help__link';
        link.textContent = '官网下载 ↗';
        link.title = '在系统默认浏览器中打开官方下载页面';
        link.addEventListener('click', () => window.api.openExternal(it.official));
        row.appendChild(link);
      }
      list.appendChild(row);
    });
    sec.appendChild(list);
    body.appendChild(sec);
  });
}

function openHelp() {
  renderHelp();
  const m = $('helpModal');
  if (m) m.hidden = false;
}

function closeHelp() {
  const m = $('helpModal');
  if (m) m.hidden = true;
}

// ---------------------------------------------------------------- 访客演示

// setGuestMode 切换访客演示：开启时把全部平台伪装成「未登录」，清空账号、
// 积分、签到记录与各类提醒，模拟朋友在全新电脑上看到的样子。不写入任何真实数据。
function setGuestMode(on) {
  state.guestMode = !!on;
  const alert = $('guestAlert');
  if (alert) alert.hidden = !state.guestMode;
  updateGuestControl();
  loadAccounts({ toastOnDone: false });
}

// updateGuestControl 依据「本机是否已有平台登录」决定访客预览入口是否可见。
//
// 访客预览的用途是：本机已登录时，让分享者看到朋友第一次打开软件的样子。
// 因此它只在「一个平台都没登录」时才有意义；已有账号时藏起来，
// 避免误点后看到「全部未登录」而误判账号丢失。
function updateGuestControl() {
  const btn = $('btnGuest');
  if (!btn) return;
  const anyLoggedIn = !!state.anyLoggedIn;
  btn.style.display = anyLoggedIn ? 'none' : '';
  if (anyLoggedIn) return;
  btn.classList.toggle('is-active', state.guestMode);
  btn.textContent = state.guestMode ? '退出预览' : '访客预览';
  btn.title = state.guestMode ? '恢复正常显示' : '预览全新电脑的初始状态（所有平台均未登录）';
}

// guestView 把单个平台压成未登录视图（仅展示，不落盘）。
function guestView(p) {
  return {
    name: p.name,
    state: '未登录',
    loggedIn: false,
    account: {},
    loginVia: p.loginVia || ''
  };
}

// ---------------------------------------------------------------- 渲染

function renderProducts() {
  const box = $('products');
  box.innerHTML = '';
  state.products.forEach((p, i) => {
    const btn = document.createElement('button');
    btn.className = 'product' + (i === state.selected ? ' is-active' : '');
    btn.type = 'button';
    btn.innerHTML = `
      <span class="product__dot ${statusClass(p)}"></span>
      <span class="product__body">
        <span class="product__name"></span>
        <span class="product__meta"></span>
      </span>`;
    btn.querySelector('.product__name').textContent = p.name;
    btn.querySelector('.product__meta').textContent = metaOf(p);
    btn.addEventListener('click', () => {
      state.selected = i;
      renderProducts();
      renderDetail();
    });
    box.appendChild(btn);
  });
}

// renderSkeleton 在首次读取时给侧栏放占位条，避免看起来像空列表。
function renderSkeleton() {
  const box = $('products');
  box.innerHTML = '';
  for (let i = 0; i < 3; i++) {
    const row = document.createElement('div');
    row.className = 'skeleton';
    row.innerHTML = '<span class="skeleton__dot"></span><span class="skeleton__bar"></span>';
    box.appendChild(row);
  }
}

// ---------------------------------------------------------------- 状态区

// showLoading 显示读取中的状态。
function showLoading() {
  $('detailEmpty').classList.remove('detail__empty--error');
  $('detailEmpty').querySelector('p').textContent = '正在读取本机登录状态…';
  const retry = $('detailEmpty').querySelector('.retry');
  if (retry) retry.remove();
  $('detailEmpty').hidden = false;
  $('detailContent').hidden = true;
}

// showError 显示读取失败的状态，并提供重试按钮。
function showError(message) {
  const box = $('detailEmpty');
  box.classList.add('detail__empty--error');
  box.querySelector('p').textContent = message;
  let retry = box.querySelector('.retry');
  if (!retry) {
    retry = document.createElement('button');
    retry.className = 'retry';
    retry.type = 'button';
    retry.textContent = '重试';
    retry.addEventListener('click', () => loadAccounts());
    box.appendChild(retry);
  }
  box.hidden = false;
  $('detailContent').hidden = true;
}

function renderDetail() {
  const p = state.products[state.selected];
  if (!p) {
    showError('没有可显示的产品信息。');
    return;
  }
  // 切换平台时重置消耗明细分页，避免停在上一个平台的页码。
  if (state.creditDetailProduct !== p.name) {
    state.creditDetailProduct = p.name;
    state.creditPage = 1;
  }
  $('detailEmpty').hidden = true;
  $('detailContent').hidden = false;

  $('productName').textContent = p.name;
  $('accountName').textContent = metaOf(p);

  const badge = $('stateBadge');
  badge.textContent = p.state || '—';
  badge.className = badgeClass(p);

  // 桌面客户端平台显示官方下载入口；点击后由主进程调用 shell.openExternal，
  // 在用户系统默认浏览器中打开，不在软件内嵌窗口里打开第三方安装页。
  state.officialUrl = officialOf(p.name);
  const officialBtn = $('btnOfficialSite');
  if (officialBtn) {
    officialBtn.hidden = !state.officialUrl;
    officialBtn.title = state.officialUrl ? `打开官网：${state.officialUrl}` : '';
  }

  // 登录来源（Web / 桌面端）：始终显示（未登录时也显示，灰色弱化），
  // 便于用户知道该去哪个端登录。失效后这枚标签能直接给出补登录的方向。
  const via = $('loginVia');
  if (p.loginVia) {
    via.textContent = p.loginVia;
    via.hidden = false;
  } else {
    via.hidden = true;
  }

  // 头像
  const avatar = $('avatar');
  const img = $('avatarImg');
  const initial = $('avatarInitial');
  const url = p.account && p.account.avatar;
  initial.textContent = initialOf(p.account && p.account.name);
  if (url) {
    img.src = url;
    img.hidden = false;
    initial.hidden = true;
    img.onerror = () => { img.hidden = true; initial.hidden = false; };
  } else {
    img.hidden = true;
    initial.hidden = false;
  }

  // 错误提示
  const err = $('heroError');
  if (p.error) {
    err.textContent = p.error;
    err.hidden = false;
  } else {
    err.hidden = true;
  }

  // 详情网格
  const grid = $('infoGrid');
  grid.innerHTML = '';
  const a = p.account || {};

  // 账户积分：累计积分为主值，今日 / 连签为辅。签到面板仍保留本次签到所得积分。
  const creditCell = document.createElement('div');
  creditCell.className = 'cell cell--credit';
  const ci = a.credits;
  const hasCredit = ci && (ci.total || ci.today);
  creditCell.innerHTML = `<div class="cell__label">账户积分</div><div class="credit__value"></div>`;
  const cv = creditCell.querySelector('.credit__value');
  if (hasCredit) {
    const main = document.createElement('span');
    main.className = 'credit__total';
    main.textContent = ci.total || '—';
    cv.appendChild(main);
    const unit = document.createElement('small');
    unit.textContent = ' 积分';
    cv.appendChild(unit);
    const bits = [];
    if (ci.plan) bits.push(ci.plan);
    if (ci.today) bits.push('今日 +' + ci.today);
    if (ci.streak) bits.push('连签 ' + ci.streak + ' 天');
    if (bits.length) {
      const sub = document.createElement('div');
      sub.className = 'credit__sub';
      sub.textContent = bits.join(' · ');
      cv.appendChild(sub);
    }
    // 积分有效期 / 倒计时：接口能查到精确到期时间时优先，否则按规则推算。
    const exp = p.expiry;
    if (exp) {
      const line = document.createElement('div');
      line.className = 'credit__expiry';
      if (exp.status === 'urgent') line.classList.add('credit__expiry--urgent');
      else if (exp.status === 'soon') line.classList.add('credit__expiry--soon');
      else if (exp.status === 'unknown' || exp.status === 'none') line.classList.add('credit__expiry--unknown');
      if (exp.expireAt && exp.countdown) {
        line.innerHTML = `有效期至 <strong></strong> · <span></span>`;
        line.querySelector('strong').textContent = exp.expireAt;
        line.querySelector('span').textContent = exp.countdown +
          (exp.status === 'urgent' ? ' · 尽快使用' : '');
      } else if (exp.status === 'permanent') {
        line.textContent = '积分长期有效';
      } else if (exp.status === 'unknown') {
        line.textContent = '积分有效期：待确认';
      } else {
        line.textContent = '暂无未过期积分记录';
      }
      if (exp.rule) {
        const hint = document.createElement('span');
        hint.className = 'credit__expiry__hint';
        hint.textContent = exp.rule + (exp.note ? `（${exp.note}）` : '');
        line.appendChild(hint);
      }
      cv.appendChild(line);
    }
  } else {
    const na = document.createElement('span');
    na.className = 'credit__na';
    na.textContent = '暂无积分数据';
    cv.appendChild(na);
  }
  grid.appendChild(creditCell);

  const cells = [
    ['账号', a.name],
    ['手机号', a.phone],
    ['邮箱', a.email],
    ['用户 ID', a.uid],
    ['有效期', a.expireAt],
    ['备注', a.note]
  ].filter(([, v]) => v);
  cells.forEach(([label, value]) => {
    const cell = document.createElement('div');
    cell.className = 'cell';
    const isMono = /ID|设备/.test(label);
    cell.innerHTML = `<div class="cell__label"></div><div class="cell__value${isMono ? ' cell__value--mono' : ''}"></div>`;
    cell.querySelector('.cell__label').textContent = label;
    cell.querySelector('.cell__value').textContent = value;
    grid.appendChild(cell);
  });

  // 左下角按钮：所有平台都保留明确入口。已登录统一显示「重新登录」，
  // 未登录按各平台的实际入口显示，避免已登录却提示首次登录文案。
  const isMeoo = /秒悟|Meoo/i.test(p.name);
  const relogin = needsRelogin(p);
  $('btnLogin').hidden = false;
  $('btnLogin').textContent = loginLabel(p);

  // 右侧详情面板里的秒悟登录模块：同样只在需要重新登录时显示。
  const meooPanel = $('meooLoginPanel');
  if (meooPanel) {
    meooPanel.hidden = !isMeoo || !relogin;
    const meooBtn = $('btnMeooLogin');
    if (meooBtn) meooBtn.textContent = p.state === '已登录' ? '重新登录' : '打开网页登录';
  }

  // 签到记录：展示本平台最近 7 天的记录（更早的在日志文件里）。
  const panel = $('resultPanel');
  const body = $('resultBody');
  const rows = historyRowsFor(p);
  if (rows.length) {
    panel.hidden = false;
    $('resultTime').textContent = rows.length + ' 条记录';
    body.innerHTML = '';
    rows.forEach((r) => {
      const row = document.createElement('div');
      row.className = 'result-row';
      row.innerHTML = `<span class="result-row__date"></span><span class="result-row__tag"></span><span class="result-row__msg"></span>`;
      row.querySelector('.result-row__date').textContent = historyDateOf(r);
      const tag = row.querySelector('.result-row__tag');
      tag.textContent = statusLabel(r.status);
      tag.className = 'result-row__tag ' + tagModifier(r.status);
      // 消息里已经带了积分数（如「今日魔粒已到账 +300」）时不再重复加前缀，
      // 否则会出现「+300 积分 · 今日魔粒已到账 +300」这种冗余。
      const msg = r.message || '';
      const withPoints = r.points && !msg.includes('+' + r.points);
      row.querySelector('.result-row__msg').textContent =
        (withPoints ? `+${r.points} 积分 · ` : '') + msg;
      body.appendChild(row);
    });
  } else {
    panel.hidden = true;
  }

  // 成长中心（只有 WorkBuddy/CodeBuddy 有）
  renderGrowth(p);
  // 统一积分明细模块：按平台能力展示，未接入的平台给出明确说明。
  renderCreditDetails(p);
}

// renderCreditDetails 渲染「积分概览 / 消耗明细 / 获得明细」三个标签页。
function renderCreditDetails(p) {
  const body = $('creditDetailBody');
  if (!body) return;
  const d = state.creditDetails[p.name];
  const tabOverview = $('tabOverview');
  const tabExpense = $('tabExpense');
  const tabIncome = $('tabIncome');
  tabOverview.classList.toggle('detail-tab--active', state.creditTab === 'overview');
  tabExpense.classList.toggle('detail-tab--active', state.creditTab === 'expense');
  tabIncome.classList.toggle('detail-tab--active', state.creditTab === 'income');
  $('creditDetailMeta').textContent = d && d.updatedAt ? '更新于 ' + d.updatedAt : '';
  body.innerHTML = '';

  if (!d || !d.available) {
    const empty = document.createElement('div');
    empty.className = 'detail-empty';
    empty.textContent = d && d.error
      ? `积分明细暂不可用：${d.error}`
      : d && d.sharedNote
        ? d.sharedNote
        : '该平台暂无可查询的积分明细接口，签到记录与积分余额仍可在上方查看。';
    body.appendChild(empty);
    return;
  }

  if (state.creditTab === 'overview') {
    renderCreditOverview(body, d);
    return;
  }
  renderCreditExpense(body, d);
}

// renderCreditOverview 按客户端「积分概览」样式展示：总剩余 + 各分组卡片。
function renderCreditOverview(body, d) {
  if (d.error) {
    const e = document.createElement('div');
    e.className = 'detail-empty';
    e.textContent = d.error;
    body.appendChild(e);
  }
  const wrap = document.createElement('div');
  wrap.className = 'detail-overview';

  // 顶部：总剩余积分大数字 + 套餐名
  if (d.totalCredits) {
    const total = document.createElement('div');
    total.className = 'detail-overview__total';
    total.innerHTML = '<strong></strong><span>总剩余积分</span><span class="detail-overview__pkg"></span>';
    total.querySelector('strong').textContent = d.totalCredits;
    if (d.packageName) total.querySelector('.detail-overview__pkg').textContent = d.packageName;
    wrap.appendChild(total);
    if (d.sharedNote) {
      const note = document.createElement('div');
      note.className = 'detail-overview__shared';
      note.textContent = d.sharedNote;
      wrap.appendChild(note);
    }
  }

  const groups = (d.overview || []).filter((g) =>
    Number(g.total || 0) > 0 || Number(g.remaining || 0) > 0 || Number(g.used || 0) > 0);
  groups.forEach((g) => {
    const card = document.createElement('div');
    card.className = 'detail-group';
    const head = document.createElement('div');
    head.className = 'detail-group__head';
    head.innerHTML = '<span class="detail-group__name"></span><span class="detail-group__time"></span>';
    head.querySelector('.detail-group__name').textContent = g.name || '';
    const time = g.refreshTime ? `下次刷新时间 ${g.refreshTime}` : (g.expireTime ? `最近到期时间 ${g.expireTime}` : '');
    head.querySelector('.detail-group__time').textContent = time;
    card.appendChild(head);

    const pct = (g.remainPct !== undefined && g.remainPct !== '') ? Number(g.remainPct) : null;
    const out = pct !== null && pct <= 0;
    const meta = document.createElement('div');
    meta.className = 'detail-group__meta';
    meta.innerHTML = '<span class="usage"></span><span class="pct"></span>';
    meta.querySelector('.usage').innerHTML = `已使用 <b>${g.used || '0'}</b> / ${g.total || '0'}`;
    const pctEl = meta.querySelector('.pct');
    pctEl.textContent = out ? '已用完' : (pct !== null ? `剩余${Math.max(0, pct)}%` : '');
    if (out) pctEl.classList.add('pct--out');
    card.appendChild(meta);

    if (pct !== null) {
      const bar = document.createElement('div');
      bar.className = 'detail-group__bar';
      const fill = document.createElement('i');
      fill.style.width = Math.max(0, Math.min(100, pct)) + '%';
      if (out) fill.classList.add('pct--out');
      bar.appendChild(fill);
      card.appendChild(bar);
    }
    wrap.appendChild(card);
  });

  if (!wrap.children.length || (!d.totalCredits && !groups.length)) {
    const e = document.createElement('div');
    e.className = 'detail-empty';
    e.textContent = '暂无积分概览数据';
    wrap.appendChild(e);
  }
  body.appendChild(wrap);
}

// renderCreditExpense 按每页 10 条分页展示消耗明细。
function renderCreditExpense(body, d) {
  const allEntries = d.entries || [];
  // 消耗/获得标签按 kind 过滤（全部标签由 overview 之外的入口保留）。
  const entries = state.creditTab === 'income'
    ? allEntries.filter((e) => e.kind === 'income')
    : allEntries.filter((e) => e.kind !== 'income');
  const PAGE = 10;
  const pages = Math.max(1, Math.ceil(entries.length / PAGE));
  if (state.creditPage > pages) state.creditPage = pages;
  if (state.creditPage < 1) state.creditPage = 1;

  if (!entries.length) {
    const e = document.createElement('div');
    e.className = 'detail-empty';
    e.textContent = state.creditTab === 'income' ? '近 90 天没有获得记录' : '近 30 天没有消耗记录';
    body.appendChild(e);
    return;
  }

  const table = document.createElement('div');
  table.className = 'detail-table';
  const head = document.createElement('div');
  head.className = 'detail-table__head';
  head.innerHTML = '<span>请求与时间</span><span style="text-align:right">积分消耗</span><span style="text-align:right">模型</span>';
  table.appendChild(head);

  const start = (state.creditPage - 1) * PAGE;
  entries.slice(start, start + PAGE).forEach((e) => {
    const row = document.createElement('div');
    row.className = 'detail-table__row';
    row.innerHTML = '<span class="detail-table__title"></span><span class="detail-table__amount"></span><span class="detail-table__model"></span>';
    const title = row.querySelector('.detail-table__title');
    title.textContent = e.title || '（无摘要）';
    if (e.time) {
      const t = document.createElement('span');
      t.className = 'detail-table__time';
      t.textContent = e.time;
      title.appendChild(t);
    }
    if (e.remark) {
      const r = document.createElement('span');
      r.className = 'detail-table__remark';
      r.textContent = e.remark;
      title.appendChild(r);
    }
    if (e.expireAt) {
      const x = document.createElement('span');
      x.className = 'detail-table__expire';
      x.textContent = '过期时间 ' + e.expireAt;
      title.appendChild(x);
    }
    const amountEl = row.querySelector('.detail-table__amount');
    amountEl.textContent = e.kind === 'income' && e.amount && !e.amount.startsWith('+')
      ? '+' + e.amount : (e.amount || '0.00');
    if (e.kind === 'income') amountEl.classList.add('detail-table__amount--income');
    row.querySelector('.detail-table__model').textContent = e.model || '';
    table.appendChild(row);
  });
  body.appendChild(table);

  if (pages > 1) {
    const pager = document.createElement('div');
    pager.className = 'detail-pager';
    pager.innerHTML =
      '<span class="detail-pager__info"></span>' +
      '<span class="detail-pager__btns">' +
        '<button class="detail-pager__btn" data-act="prev" type="button">上一页</button>' +
        '<span class="detail-pager__page"></span>' +
        '<button class="detail-pager__btn" data-act="next" type="button">下一页</button>' +
      '</span>';
    pager.querySelector('.detail-pager__info').textContent = `共 ${entries.length} 条，每页 ${PAGE} 条`;
    pager.querySelector('.detail-pager__page').textContent = `${state.creditPage} / ${pages}`;
    const prev = pager.querySelector('[data-act="prev"]');
    const next = pager.querySelector('[data-act="next"]');
    prev.disabled = state.creditPage <= 1;
    next.disabled = state.creditPage >= pages;
    prev.addEventListener('click', () => { if (state.creditPage > 1) { state.creditPage--; renderDetail(); } });
    next.addEventListener('click', () => { if (state.creditPage < pages) { state.creditPage++; renderDetail(); } });
    body.appendChild(pager);
  }
}

$('tabOverview').addEventListener('click', () => {
  state.creditTab = 'overview';
  renderDetail();
});
$('tabExpense').addEventListener('click', () => {
  state.creditTab = 'expense';
  state.creditPage = 1;
  renderDetail();
});
$('tabIncome').addEventListener('click', () => {
  state.creditTab = 'income';
  state.creditPage = 1;
  renderDetail();
});

// renderGrowth 渲染成长中心面板：能量 / 连签 / 上次积分 + 逐步骤明细。
function renderGrowth(p) {
  const panel = $('growthPanel');
  const g = p.growth;
  if (!g || !g.available) {
    panel.hidden = true;
    return;
  }
  panel.hidden = false;

  $('growthUpdated').textContent = g.updatedAt ? '更新于 ' + g.updatedAt : '';

  // 统计条
  const stats = $('growthStats');
  stats.innerHTML = '';
  const cards = [
    ['能量', g.energy, '点'],
    ['连签', g.streakDays, '天'],
    ['上次获得', g.credits, '积分']
  ];
  cards.forEach(([label, value, unit]) => {
    const card = document.createElement('div');
    card.className = 'growth__stat';
    const has = value !== null && value !== undefined;
    card.innerHTML = `<div class="growth__stat-label"></div><div class="growth__stat-value"></div>`;
    card.querySelector('.growth__stat-label').textContent = label;
    const v = card.querySelector('.growth__stat-value');
    v.textContent = has ? String(value) : '—';
    if (has) {
      const small = document.createElement('small');
      small.textContent = unit;
      v.appendChild(small);
    }
    stats.appendChild(card);
  });

  // 步骤明细
  const body = $('growthSteps');
  body.innerHTML = '';
  if (g.error) {
    const row = document.createElement('div');
    row.className = 'gstep gstep--fail';
    row.innerHTML = '<span class="gstep__icon">!</span><span class="gstep__name">成长中心</span><span class="gstep__msg"></span>';
    row.querySelector('.gstep__msg').textContent = g.error;
    body.appendChild(row);
  }
  const icons = { ok: '✓', skip: '·', fail: '✕', info: 'i' };
  (g.steps || []).forEach((s) => {
    const row = document.createElement('div');
    row.className = 'gstep gstep--' + (s.status || 'skip');
    row.innerHTML = `<span class="gstep__icon"></span><span class="gstep__name"></span><span class="gstep__msg"></span>`;
    row.querySelector('.gstep__icon').textContent = icons[s.status] || '·';
    row.querySelector('.gstep__name').textContent = s.name || '';
    row.querySelector('.gstep__msg').textContent = s.message || '';
    body.appendChild(row);
  });
  if (!(g.steps || []).length && !g.error) {
    const row = document.createElement('div');
    row.className = 'gstep gstep--skip';
    row.innerHTML = '<span class="gstep__icon">·</span><span class="gstep__name">成长中心</span><span class="gstep__msg"></span>';
    row.querySelector('.gstep__msg').textContent = '还没有跑过，点右上角「一键领取」执行一轮。';
    body.appendChild(row);
  }
}

// ---------------------------------------------------------------- 并发与冷却

// 操作冷却：写接口（签到/兑换/抽奖）都有频控，连点会打出重复请求，
// 所以每次动作结束后再锁一小段时间，期间忽略重复点击。
const COOLDOWN_MS = {
  checkin: 4000,
  login: 5000,
  refresh: 1200,
  growth: 8000
};

const cooldowns = {};

// isCooling 判断某个动作是否还在冷却期内。
function isCooling(key) {
  return Date.now() < (cooldowns[key] || 0);
}

// beginCooldown 启动冷却：按钮保持禁用，直到冷却结束才恢复。
function beginCooldown(key, btn, busyText, idleText) {
  const ms = COOLDOWN_MS[key] || 2000;
  cooldowns[key] = Date.now() + ms;
  if (!btn) return;
  btn.disabled = true;
  if (busyText) btn.textContent = busyText;
  setTimeout(() => {
    if (idleText) btn.textContent = idleText;
    btn.disabled = state.busy || isCooling(key);
  }, ms + 60);
}

// setBusy 统一管理按钮的可用状态（进行中或冷却中都禁用）。
function setBusy(busy) {
  state.busy = busy;
  const pairs = [
    ['btnCheckin', 'checkin'],
    ['btnRefresh', 'refresh'],
    ['btnLogin', 'login'],
    ['btnMeooLogin', 'login'],
    ['btnGrowth', 'growth']
  ];
  pairs.forEach(([id, key]) => {
    const btn = $(id);
    if (btn) btn.disabled = busy || isCooling(key);
  });
  const btn = $('btnCheckin');
  if (btn) {
    btn.innerHTML = busy
      ? '<svg viewBox="0 0 16 16" class="btn__icon"><path d="M8 1.6a6.4 6.4 0 1 0 6.4 6.4"/></svg> 签到中…'
      : '<svg viewBox="0 0 16 16" class="btn__icon"><path d="M3 8.5l3.2 3.2L13 5"/></svg> 立即签到';
  }
}

// ---------------------------------------------------------------- 数据

async function loadAccounts(options = {}) {
  const { first = false, toastOnDone = true } = options;
  if (first) {
    showLoading();
    renderSkeleton();
  }
  try {
    const [data, expiryData, detailData, taskData] = await Promise.all([
      window.api.accounts(),
      window.api.expiryCheck().catch(() => ({ products: [] })),
      window.api.creditDetails().catch(() => ({ products: [] })),
      window.api.taskCenter().catch(() => null)
    ]);
    state.products = data.products || [];
    state.expiries = expiryData.products || [];
    state.creditDetails = {};
    for (const d of detailData.products || []) {
      if (d && d.product) state.creditDetails[d.product] = d;
    }
    if (taskData) state.taskStatus = taskData;

    // 是否已有平台登录：决定了访客预览入口是否展示。
    // 注意要在「压平数据」之前用真实数据判断，否则永远算成未登录。
    state.anyLoggedIn = state.products.some((p) => p && p.loggedIn);
    if (state.anyLoggedIn && state.guestMode) {
      // 已有登录态却停留在访客视图：自动退出，避免用户以为账号丢了。
      state.guestMode = false;
      const alert = $('guestAlert');
      if (alert) alert.hidden = true;
    }
    updateGuestControl();

    // 访客演示：压平账号/积分/记录/提醒，只留平台名与登录来源，
    // 让分享者在已登录的本机上也能看到「全新用户」的干净初始状态。
    if (state.guestMode) {
      state.products = state.products.map(guestView);
      state.expiries = [];
      state.creditDetails = {};
      state.taskStatus = null;
      state.lastResults = [];
    }

    if (state.selected >= state.products.length) state.selected = 0;
    renderProducts();
    renderDetail();
    renderExpiryAlert();
    renderTaskAlert();
    if (state.guestMode) {
      const sa = $('sessionAlert');
      if (sa) sa.hidden = true;
    }
    if (toastOnDone) toast('账号信息已刷新');
    return true;
  } catch (err) {
    const msg = (err && err.message ? err.message : String(err));
    if (state.products.length) {
      // 已有数据时保留界面，只提示错误
      renderDetail();
      toast('读取登录态失败：' + msg, true);
    } else {
      showError('读取本机登录状态失败：' + msg);
    }
    return false;
  }
}

async function runCheckin() {
  if (state.guestMode) { toast('访客预览模式：仅供查看，退出预览后可签到'); return; }
  if (state.busy || isCooling('checkin')) return;
  setBusy(true);
  beginCooldown('checkin', $('btnCheckin'), null, null);
  toast('正在签到…');
  try {
    const data = await window.api.checkin();
    state.lastResults = data.results || [];
    await loadAccounts({ toastOnDone: false });
    const ok = state.lastResults.filter((r) => r.status === 'success' || r.status === 'already').length;
    // 失败 / 需登录的平台跳过，提示由用户后续手动签到或登录。
    const pending = state.lastResults.filter((r) => r.status === 'error' || r.needsAttention).length;
    toast(`签到完成：成功 ${ok}${pending ? `，${pending} 项待手动处理` : ''}`, pending > 0);
    window.api.reportTray(state.lastResults.length ? `成功 ${ok}${pending ? ` / 待手动 ${pending}` : ''}` : '');
    setAutoStatus(pending > 0 ? 'warn' : 'done', `手动补做完成 · 成功 ${ok}${pending ? `，${pending} 项待手动处理` : ''}`);
  } catch (err) {
    toast('签到失败：' + (err && err.message ? err.message : err), true);
  } finally {
    setBusy(false);
  }
}

async function runLogin(button) {
  if (state.guestMode) { toast('访客预览模式：仅供查看，退出预览后可登录'); return; }
  if (state.busy || isCooling('login')) return;
  const p = state.products[state.selected];
  if (!p) return;
  const loginBtn = button || $('btnLogin');
  // 纯客户端平台没有软件内登录流程，按钮仅用于查看登录说明。
  if (!supportsInAppLogin(p)) {
    openHelp();
    toast('请按登录说明在本机安装并登录对应客户端');
    return;
  }
  const isQoder = /Qoder/i.test(p.name);
  const isMeoo = /秒悟|Meoo/i.test(p.name);
  const webSite = webSiteOf(p);
  const label = loginLabel(p);
  setBusy(true);
  beginCooldown('login', loginBtn, '登录中…', label);
  try {
    let result;
    if (webSite) {
      toast(webSite === 'workbuddy'
        ? '正在打开 WorkBuddy 官网，请用微信扫码或手机号登录…'
        : webSite === 'minimax'
          ? '正在打开 MiniMax Code 网页端，请用手机号+验证码登录…'
          : webSite === 'trae'
            ? '正在打开 Trae CN 网页端，请用手机号或扫码登录…'
            : webSite === 'astudio'
              ? '正在打开讯飞星辰 AStudio 网页端，请用手机号登录…'
              : '正在打开登录页，请用手机号+验证码完成登录…');
      result = await window.api.loginWeb(webSite);
      toast(result && result.ok ? '登录成功，正在刷新账号信息…' : '登录未完成');
    } else if (isMeoo) {
      toast('正在打开秒悟网页，请完成阿里云账号 / 手机号登录…');
      result = await window.api.loginMeoo();
      const who = result && result.user && (result.user.name || result.user.user_id);
      const amount = result && result.amount;
      toast(who
        ? `登录成功${who ? `（${who}）` : ''}${amount ? `，今日积分 +${amount}` : ''}`
        : '登录成功，正在刷新账号信息…');
    } else if (isQoder) {
      toast('正在打开 Qoder 登录页，请输入手机号和验证码…');
      result = await window.api.loginQoder();
      const c = result && result.credits;
      toast(c && c.total ? `登录成功，当前积分 ${c.total}` : '登录成功，正在刷新…');
    } else {
      toast('正在打开浏览器，请用微信扫码登录…');
      await window.api.login(p.name);
      toast('登录成功，正在刷新账号信息…');
    }
    // 登录后立即补跑一轮签到：web 登录态是此时才拿到的，之前启动自动签到可能
    // 因为未登录而记了「跳过」，需要刷新成已登录后的真实签到结果与积分。
    if (isMeoo || isQoder || webSite) {
      try {
        const data = await window.api.checkin();
        if (data && Array.isArray(data.results)) state.lastResults = data.results;
      } catch (_) { /* 签不到不覆盖登录成功提示，账号信息仍会刷新 */ }
    }
    await loadAccounts({ toastOnDone: false });
  } catch (err) {
    toast('登录失败：' + (err && err.message ? err.message : err), true);
  } finally {
    setBusy(false);
  }
}

async function runGrowth() {
  if (state.guestMode) { toast('访客预览模式：仅供查看'); return; }
  if (state.busy || isCooling('growth')) return;
  const p = state.products[state.selected];
  if (!p || !p.growth || !p.growth.available) {
    toast('该产品没有成长中心', true);
    return;
  }
  setBusy(true);
  const btn = $('btnGrowth');
  beginCooldown('growth', btn, '领取中…', '一键领取');
  toast('正在跑成长中心（领礼物 / 任务 / 补登 / 兑换 / 抽奖）…');
  try {
    const data = await window.api.growth();
    const g = data.growth || data;
    if (g && g.error) {
      toast('成长中心：' + g.error, true);
    } else {
      toast('成长中心执行完成');
    }
    await loadAccounts({ toastOnDone: false });
    setAutoStatus('done', '手动补做完成 · 成长中心已执行一轮');
  } catch (err) {
    toast('成长中心失败：' + (err && err.message ? err.message : err), true);
    setAutoStatus('error', '成长中心失败：' + (err && err.message ? err.message : err));
  } finally {
    setBusy(false);
  }
}

// ---------------------------------------------------------------- 事件

document.querySelectorAll('[data-win]').forEach((btn) => {
  btn.addEventListener('click', () => window.api.windowAction(btn.dataset.win));
});

$('btnCheckin').addEventListener('click', runCheckin);
$('btnLogin').addEventListener('click', () => runLogin($('btnLogin')));
const btnMeooLogin = $('btnMeooLogin');
if (btnMeooLogin) btnMeooLogin.addEventListener('click', () => runLogin(btnMeooLogin));
$('btnRefresh').addEventListener('click', async () => {
  const btn = $('btnRefresh');
  if (btn.disabled || isCooling('refresh')) return;
  beginCooldown('refresh', btn, null, null);
  btn.classList.add('is-spinning');
  try {
    await loadAccounts();
  } finally {
    btn.classList.remove('is-spinning');
    btn.disabled = state.busy || isCooling('refresh');
  }
});
$('btnLog').addEventListener('click', () => window.api.openLog());
$('btnGrowth').addEventListener('click', runGrowth);

// 使用帮助弹层
const btnOfficialSite = $('btnOfficialSite');
if (btnOfficialSite) {
  btnOfficialSite.addEventListener('click', () => {
    if (state.officialUrl) window.api.openExternal(state.officialUrl);
  });
}

const btnHelp = $('btnHelp');
if (btnHelp) btnHelp.addEventListener('click', openHelp);
const btnHelpClose = $('btnHelpClose');
if (btnHelpClose) btnHelpClose.addEventListener('click', closeHelp);
const btnHelpDone = $('btnHelpDone');
if (btnHelpDone) btnHelpDone.addEventListener('click', closeHelp);
const helpBackdrop = $('helpBackdrop');
if (helpBackdrop) helpBackdrop.addEventListener('click', closeHelp);
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !$('helpModal').hidden) closeHelp();
});

// macOS：.app 通过拖到废纸篓卸载，隐藏应用内的「卸载软件」按钮，
// 避免点了之后只弹一句提示，徒增困惑。
if (window.api && window.api.platform === 'darwin') {
  const ub = $('btnUninstall');
  if (ub) ub.style.display = 'none';
}

// 访客预览开关
const btnGuest = $('btnGuest');
if (btnGuest) btnGuest.addEventListener('click', () => setGuestMode(!state.guestMode));

// 卸载软件：主进程先弹原生确认框；确认后启动独立清理脚本并退出应用。
const btnUninstall = $('btnUninstall');
if (btnUninstall) {
  btnUninstall.addEventListener('click', async () => {
    btnUninstall.disabled = true;
    try {
      const result = await window.api.uninstall();
      if (result && result.ok) {
        toast('正在卸载，软件即将关闭…');
      } else if (result && !result.cancelled) {
        toast((result && result.message) || '卸载未完成', true);
      }
    } catch (err) {
      toast('卸载失败：' + (err && err.message ? err.message : String(err)), true);
    } finally {
      btnUninstall.disabled = false;
    }
  });
}

// setAutoStatus 更新自动任务状态条。
function setAutoStatus(state, text) {
  const bar = $('autoBar');
  const icon = $('autoIcon');
  const label = $('autoText');
  if (!state) {
    bar.hidden = true;
    return;
  }
  bar.hidden = false;
  bar.className = 'autobar autobar--' + state;
  label.textContent = text || '';
  icon.textContent = { running: '⟳', done: '✓', warn: '!', error: '×' }[state] || '·';
}

// 主进程发来的自动任务状态
window.api.onAutoStatus(async (payload) => {
  if (!payload) return;
  setAutoStatus(payload.state, payload.text);
  // 自动执行的结果也要落到签到记录面板里
  if (Array.isArray(payload.results) && payload.results.length) {
    state.lastResults = payload.results;
    renderProducts();
    renderDetail();
    // 签到历史是 Go 侧落盘的（每个平台保留最近 7 天），内存里的结果
    // 只有本轮。重新拉一次账号数据才能把跨天的历史也读出来。
    await loadAccounts({ toastOnDone: false });
  }
});

// 主进程发来的提示（例如巡检发现异常）
window.api.onToast((payload) => {
  if (payload && payload.text) toast(payload.text, payload.type === 'error');
});

// 会话健康巡检结果：有平台登录过期时显示横幅，点击直达登录。
let expiredSessions = [];
function renderSessionAlert() {
  const box = $('sessionAlert');
  if (!box) return;
  const first = expiredSessions[0];
  if (!first) { box.hidden = true; return; }
  box.hidden = false;
  $('sessionAlertTitle').textContent = `${first.product} 登录已过期`;
  const names = expiredSessions.map((s) => s.product).join('、');
  $('sessionAlertText').textContent = `${names} · 重新登录后会自动补签当天积分`;
}
$('sessionAlertBtn').addEventListener('click', () => {
  const first = expiredSessions[0];
  if (!first) return;
  // 找到对应产品并选中，然后直接触发该产品的 Web 登录。
  const idx = state.products.findIndex((p) => p.name === first.product);
  if (idx >= 0) {
    state.selected = idx;
    renderProducts();
    renderDetail();
  }
  runLogin($('btnLogin'));
});
window.api.onSessionAlert((payload) => {
  if (!payload) return;
  expiredSessions = (payload.expired && payload.expired.slice()) || [];
  renderSessionAlert();
  // 网页登录刚保存成功时会带 relogged：立刻重读一次登录态，
  // 不必等 runLogin 里那轮签到跑完（签到可能较慢，界面会一直显示旧的「需要登录」）。
  if (payload.relogged && !state.guestMode) loadAccounts({ toastOnDone: false });
});

// 积分到期提醒：urgent（24 小时内）优先，其次 soon（72 小时内）。
// 主进程每小时推一次，界面刷新时也会重新计算，避免长时间开着窗口错过。
function renderExpiryAlert() {
  const box = $('expiryAlert');
  if (!box) return;
  const loggedIn = new Set(state.products.filter((p) => p.loggedIn).map((p) => p.name));
  // 只对当前已登录的平台提醒；未登录平台的有效期规则只是静态推算，不代表账户里真的有积分。
  const list = state.expiries.filter((e) =>
    e && (e.status === 'urgent' || e.status === 'soon') && loggedIn.has(e.product));
  const order = { urgent: 0, soon: 1 };
  list.sort((a, b) => (order[a.status] - order[b.status]) ||
    String(a.expireAt || '').localeCompare(String(b.expireAt || '')));
  if (!list.length) { box.hidden = true; return; }
  const first = list[0];
  box.hidden = false;
  box.classList.toggle('expiry-alert--soon', first.status === 'soon');
  $('expiryAlertTitle').textContent = first.status === 'urgent'
    ? `${first.product} 积分即将过期`
    : `${list.length} 个平台积分即将到期`;
  $('expiryAlertText').textContent = list
    .map((e) => `${e.product} ${e.expireAt}（${e.countdown}）`)
    .join('；');
  $('expiryAlertBtn').dataset.product = first.product;
}
$('expiryAlertBtn').addEventListener('click', () => {
  const name = $('expiryAlertBtn').dataset.product;
  const idx = state.products.findIndex((p) => p.name === name);
  if (idx < 0) return;
  state.selected = idx;
  renderProducts();
  renderDetail();
});
window.api.onExpiryAlert((payload) => {
  if (!payload) return;
  state.expiries = (payload.products && payload.products.slice()) || [];
  renderExpiryAlert();
});

// 每日任务提醒：只有智谱未完成的每日任务会触发；主进程每小时推一次。
const TASK_URL = 'https://agentmore.chatglm.cn/';
function renderTaskAlert() {
  const box = $('taskAlert');
  if (!box) return;
  const s = state.taskStatus;
  const pending = s && !s.error ? (s.pending || []) : [];
  if (!pending.length) { box.hidden = true; return; }
  box.hidden = false;
  const totalReward = pending.reduce((sum, t) => sum + (Number(t.points) || 0), 0);
  $('taskAlertTitle').textContent = `${s.product} 今日还有 ${pending.length} 项任务未完成`;
  $('taskAlertText').textContent = `${pending.map((t) => t.title).join('、')}` +
    (totalReward > 0 ? ` · 共可领 ${totalReward} 积分` : '');
}
$('taskAlertBtn').addEventListener('click', () => window.api.openExternal(TASK_URL));
window.api.onTaskAlert((payload) => {
  if (!payload) return;
  state.taskStatus = payload;
  renderTaskAlert();
});

window.api.onMenu(async (action) => {
  if (action === 'checkin') runCheckin();
  else if (action === 'refresh') loadAccounts();
});

// 时钟
function tick() {
  const d = new Date();
  const p = (n) => String(n).padStart(2, '0');
  $('clock').textContent = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}
tick();
setInterval(tick, 1000);

// 定时信息
window.api.config().then((cfg) => {
  if (cfg && cfg.scheduleEnabled) {
    const fmt = (h, m) => `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
    const morning = fmt(cfg.scheduleHour, cfg.scheduleMinute);
    const evening = cfg.scheduleEveningEnabled === false
      ? ''
      : ` / ${fmt(cfg.scheduleEveningHour || 17, cfg.scheduleEveningMinute || 0)}`;
    $('scheduleValue').textContent = `每天 ${morning}${evening}`;
  } else {
    $('scheduleValue').textContent = '未启用';
  }
  // 成长中心巡检间隔（小时扫一次，Buddy 旅行回来就能领奖并继续出发）
  const watch = cfg && cfg.growthWatchMinutes;
  if (watch === 0 || watch === undefined || watch === null) {
    $('watchValue').textContent = '未启用';
  } else {
    $('watchValue').textContent = watch >= 60
      ? `每 ${Math.round(watch / 60)} 小时`
      : `每 ${watch} 分钟`;
  }
}).catch(() => {
  $('scheduleValue').textContent = '—';
  $('watchValue').textContent = '—';
});

loadAccounts({ first: true, toastOnDone: false });
