// 卸载辅助模块：生成并启动一个独立于 Electron 的清理脚本。
//
// 为什么需要独立脚本：Windows 不允许删除正在运行的 exe 及其占用的 DLL，所以
// 必须由应用退出后的另一个进程来完成「调用系统卸载器 + 删除安装目录」。
// 用 PowerShell 而不是 cmd：中文安装目录在 cmd 下受代码页影响容易乱码，且
// Get-Process / Remove-Item 对长路径和占用文件处理更稳。脚本用 UTF-8 BOM
// 写入，兼容 Windows PowerShell 5.1。
'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');

// findUninstaller 在安装目录里找 NSIS 生成的卸载器。
// electron-builder 默认名通常是 "Uninstall AI 签到.exe"，也有版本叫 uninst.exe。
function findUninstaller(installDir) {
  try {
    for (const name of fs.readdirSync(installDir)) {
      if (!/\.exe$/i.test(name)) continue;
      if (/^(uninst|卸载)|uninstall/i.test(name)) {
        const full = path.join(installDir, name);
        if (fs.statSync(full).isFile()) return full;
      }
    }
  } catch (_) {
    // 目录不可读就当作没有卸载器，退化为直接删目录
  }
  return '';
}

// isSafeInstallDir 做删除前的硬校验，避免路径异常导致误删系统或个人目录。
function isSafeInstallDir(dir, exePath) {
  if (!dir || !path.isAbsolute(dir)) return false;
  const resolved = path.resolve(dir);
  const normalized = resolved.toLowerCase();
  const parsed = path.parse(resolved);
  if (!parsed.root || normalized === parsed.root.toLowerCase()) return false;

  const roots = [
    process.env.windir,
    process.env.systemroot,
    process.env.programfiles,
    process.env['programfiles(x86)'],
    process.env.localappdata,
    process.env.appdata,
    process.env.userprofile
  ].filter(Boolean).map((p) => path.resolve(p).toLowerCase());
  if (roots.includes(normalized)) return false;

  // 必须是 exe 所在的那一层目录，且 exe 名字符合本产品
  if (exePath) {
    if (path.resolve(path.dirname(exePath)).toLowerCase() !== normalized) return false;
    if (path.basename(exePath).toLowerCase() !== 'ai 签到.exe') return false;
  }
  // 必须有应用特征文件，进一步确认这是安装目录而不是随便一个同名文件夹
  if (!fs.existsSync(path.join(resolved, 'resources', 'app.asar'))) return false;
  return true;
}

// psQuote 生成 PowerShell 单引号字符串字面量（内部单引号翻倍）。
function psQuote(value) {
  return "'" + String(value).replace(/'/g, "''") + "'";
}

// buildUninstallScript 生成清理脚本内容。
//
// 流程：等主程序退出（最多 60 秒）→ 静默调用系统卸载器并等其退出 →
// 等所有「从安装目录运行」的进程退出 → 多轮删除整个安装目录 → 删除脚本自身。
//
// 为什么需要第 3 步：NSIS 卸载器会把自身复制到 %TEMP% 再重新启动，副本进程的
// 工作目录仍是 $INSTDIR。此时目录被占用，删除只会清空文件、留下空文件夹；
// 旧实现只重试 30×400ms（12 秒），卸载器稍慢就放弃，于是残留空目录。
function buildUninstallScript(installDir, pid, uninstallerPath) {
  const uninst = uninstallerPath
    ? `$uninst = ${psQuote(uninstallerPath)}`
    : '$uninst = $null';
  // 生成期就把 cmd 的参数拼好，避免运行期嵌套引号在中文/空格路径上出错。
  const rdArgs = psQuote('/c rd /s /q "' + installDir + '"');
  return [
    '$ErrorActionPreference = "SilentlyContinue"',
    `$waitPid = [int]${Number(pid) || 0}`,
    `$dir = ${psQuote(installDir)}`,
    uninst,
    `$rdArgs = ${rdArgs}`,
    // 卸载日志：出问题时可追溯（写失败不影响卸载）
    '$logDir = Join-Path $env:LOCALAPPDATA "AICheckin"',
    'New-Item -ItemType Directory -Path $logDir -Force | Out-Null',
    '$log = Join-Path $logDir "uninstall.log"',
    'function WriteLog($m) { Add-Content -LiteralPath $log -Value ((Get-Date -Format "yyyy-MM-dd HH:mm:ss") + "  " + $m) }',
    'WriteLog "=== 开始卸载 dir=$dir waitPid=$waitPid uninst=$uninst"',
    // 1) 等主程序退出
    '$deadline = (Get-Date).AddSeconds(60)',
    'while ((Get-Process -Id $waitPid -ErrorAction SilentlyContinue) -and (Get-Date) -lt $deadline) {',
    '  Start-Sleep -Milliseconds 400',
    '}',
    // 2) 静默调用卸载器；用 -PassThru + WaitForExit，比 -Wait 更能确认退出
    'if ($uninst -and (Test-Path -LiteralPath $uninst)) {',
    '  try {',
    '    $p = Start-Process -FilePath $uninst -ArgumentList "/S" -PassThru -WindowStyle Hidden',
    '    if ($p) { [void]$p.WaitForExit(180000) }',
    '  } catch { WriteLog ("卸载器启动失败: " + $_.Exception.Message) }',
    '}',
    // 3) 等应用自身的子进程（GPU/渲染/工具进程，Path 在安装目录内）退出
    '$soft = (Get-Date).AddSeconds(30)',
    'while ((Get-Date) -lt $soft) {',
    '  $busy = @(Get-Process -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($dir, [System.StringComparison]::OrdinalIgnoreCase) } catch { $false } })',
    '  if ($busy.Count -eq 0) { break }',
    '  Start-Sleep -Milliseconds 500',
    '}',
    // 4) 多轮删除，最长约 2 分钟。
    // 关键点：卸载器的临时副本以 $INSTDIR 为工作目录（CWD），只要它没退出，
    // 目录就删不掉——文件会被清空但留空目录。这里持续重试直到 CWD 释放，
    // 而不是固定 12 秒后放弃。
    'for ($i = 0; $i -lt 240; $i++) {',
    '  if (-not (Test-Path -LiteralPath $dir)) { break }',
    '  try { [System.IO.Directory]::Delete($dir, $true) } catch {}',
    '  if (Test-Path -LiteralPath $dir) {',
    '    try { Start-Process -FilePath $env:ComSpec -ArgumentList $rdArgs -Wait -WindowStyle Hidden } catch {}',
    '  }',
    '  if (Test-Path -LiteralPath $dir) {',
    '    $left = @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue)',
    '    if ($left.Count -eq 0) { try { [System.IO.Directory]::Delete($dir, $false) } catch {} }',
    '    Start-Sleep -Milliseconds 500',
    '  }',
    '}',
    'WriteLog ("=== 结束 exists=" + (Test-Path -LiteralPath $dir) + " dir=$dir")',
    'Remove-Item -LiteralPath $PSCommandPath -Force'
  ].join('\r\n') + '\r\n';
}

// startUninstall 把脚本写到临时目录并脱离父进程启动，返回脚本路径供调用方记录。
function startUninstall(opts) {
  const installDir = opts.installDir;
  const pid = opts.pid;
  const uninstallerPath = opts.uninstallerPath || '';
  if (!isSafeInstallDir(installDir, opts.exePath)) {
    throw new Error('拒绝卸载：安装目录校验失败');
  }
  const script = path.join(
    os.tmpdir(),
    `ai-checkin-uninstall-${process.pid}-${Date.now()}.ps1`
  );
  // BOM 让 Windows PowerShell 5.1 正确识别 UTF-8 中文路径
  fs.writeFileSync(script, '\uFEFF' + buildUninstallScript(installDir, pid, uninstallerPath), 'utf8');
  const child = spawn('powershell.exe', [
    '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
    '-WindowStyle', 'Hidden', '-File', script
  ], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    cwd: os.tmpdir()
  });
  child.unref();
  return { script, childPid: child.pid };
}

module.exports = {
  findUninstaller,
  isSafeInstallDir,
  buildUninstallScript,
  startUninstall
};
