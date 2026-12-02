// 预加载脚本：在隔离上下文中暴露一组最小、可控的接口给渲染进程。
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('api', {
  accounts: () => ipcRenderer.invoke('accounts'),
  checkin: () => ipcRenderer.invoke('checkin'),
  login: (product) => ipcRenderer.invoke('login', product),
  loginQoder: () => ipcRenderer.invoke('login-qoder'),
  loginMeoo: () => ipcRenderer.invoke('login-meoo'),
  loginWeb: (site) => ipcRenderer.invoke('login-web', site),
  openLog: () => ipcRenderer.invoke('open-log'),
  growth: () => ipcRenderer.invoke('growth'),
  config: () => ipcRenderer.invoke('config'),
  sessionHealth: () => ipcRenderer.invoke('session-health'),
  expiryCheck: () => ipcRenderer.invoke('expiry-check'),
  creditDetails: () => ipcRenderer.invoke('credit-details'),
  taskCenter: () => ipcRenderer.invoke('task-center'),
  uninstall: () => ipcRenderer.invoke('uninstall'),
  platform: process.platform, // darwin 时渲染层隐藏「卸载软件」按钮

  windowAction: (action) => ipcRenderer.send('window', action),
  reportTray: (state) => ipcRenderer.send('tray-state', state),
  openExternal: (url) => ipcRenderer.send('open-external', url),

  onMenu: (cb) => ipcRenderer.on('menu', (_e, payload) => cb(payload)),
  onToast: (cb) => ipcRenderer.on('toast', (_e, payload) => cb(payload)),
  onAutoStatus: (cb) => ipcRenderer.on('auto-status', (_e, payload) => cb(payload)),
  onSessionAlert: (cb) => ipcRenderer.on('session-alert', (_e, payload) => cb(payload)),
  onExpiryAlert: (cb) => ipcRenderer.on('expiry-alert', (_e, payload) => cb(payload)),
  onTaskAlert: (cb) => ipcRenderer.on('task-alert', (_e, payload) => cb(payload))
});
