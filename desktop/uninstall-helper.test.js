'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawn, spawnSync } = require('child_process');
const {
  findUninstaller,
  isSafeInstallDir,
  buildUninstallScript
} = require('./uninstall-helper');

function makeFakeInstall() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aicheckin-uninst-test-'));
  const dir = path.join(root, 'AI 签到');
  fs.mkdirSync(path.join(dir, 'resources'), { recursive: true });
  fs.writeFileSync(path.join(dir, 'AI 签到.exe'), 'fake');
  fs.writeFileSync(path.join(dir, 'resources', 'app.asar'), 'fake');
  return { root, dir };
}

test('findUninstaller 找到 NSIS 卸载器', () => {
  const { root, dir } = makeFakeInstall();
  const uninst = path.join(dir, 'Uninstall AI 签到.exe');
  fs.writeFileSync(uninst, 'fake');
  assert.equal(findUninstaller(dir), uninst);
  fs.rmSync(root, { recursive: true, force: true });
});

test('isSafeInstallDir 拒绝不安全目录', () => {
  const { root, dir } = makeFakeInstall();
  const exe = path.join(dir, 'AI 签到.exe');
  assert.equal(isSafeInstallDir(dir, exe), true);
  assert.equal(isSafeInstallDir(path.parse(dir).root, undefined), false);
  assert.equal(isSafeInstallDir(dir, path.join(dir, 'other.exe')), false);
  assert.equal(isSafeInstallDir(os.tmpdir(), undefined), false);
  fs.rmSync(root, { recursive: true, force: true });
});

test('buildUninstallScript 包含等待、静默卸载与递归删除', () => {
  const script = buildUninstallScript(
    'C:\\Program Files\\AI 签到',
    1234,
    'C:\\Program Files\\AI 签到\\Uninstall AI 签到.exe'
  );
  assert.ok(script.includes('$waitPid = [int]1234'));
  assert.ok(script.includes("Get-Process -Id $waitPid"));
  assert.ok(script.includes('Start-Process -FilePath $uninst -ArgumentList "/S" -PassThru'));
  assert.ok(script.includes('WaitForExit(180000)'));
  assert.ok(script.includes('StartsWith($dir'));
  assert.ok(script.includes('[System.IO.Directory]::Delete($dir, $true)'));
  assert.ok(script.includes('rd /s /q'));
  assert.ok(script.includes('[System.IO.Directory]::Delete($dir, $false)'));
  assert.ok(script.includes('uninstall.log'));
});

test('清理脚本删除整个安装目录（含中文路径和残留文件）', () => {
  const { root, dir } = makeFakeInstall();
  fs.writeFileSync(path.join(dir, '残留文件.txt'), 'residue');
  const script = path.join(root, 'cleanup.ps1');
  fs.writeFileSync(script, '\uFEFF' + buildUninstallScript(dir, 999999, ''), 'utf8');

  const r = spawnSync('powershell.exe', [
    '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
    '-WindowStyle', 'Hidden', '-File', script
  ], { windowsHide: true, encoding: 'utf8' });
  assert.equal(r.status, 0, r.stderr || r.stdout);
  assert.equal(fs.existsSync(dir), false, '安装目录应被彻底删除');
  fs.rmSync(root, { recursive: true, force: true });
});

test('清理脚本会删除空的安装目录（复现用户反馈）', () => {
  // 文件已被卸载器删干净、只剩空文件夹：脚本必须把空目录本身也删掉。
  const { root, dir } = makeFakeInstall();
  fs.rmSync(path.join(dir, 'resources'), { recursive: true, force: true });
  fs.unlinkSync(path.join(dir, 'AI 签到.exe'));
  assert.equal(fs.readdirSync(dir).length, 0, '前置条件：目录应为空');
  const script = path.join(root, 'cleanup.ps1');
  fs.writeFileSync(script, '\uFEFF' + buildUninstallScript(dir, 999999, ''), 'utf8');

  const r = spawnSync('powershell.exe', [
    '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
    '-WindowStyle', 'Hidden', '-File', script
  ], { windowsHide: true, encoding: 'utf8' });
  assert.equal(r.status, 0, r.stderr || r.stdout);
  assert.equal(fs.existsSync(dir), false, '空的安装目录也必须被删除');
  fs.rmSync(root, { recursive: true, force: true });
});

test('清理脚本删除多层嵌套与只读文件', () => {  const { root, dir } = makeFakeInstall();
  const deep = path.join(dir, 'win-unpacked', 'resources', 'app.asar.unpacked', 'node_modules');
  fs.mkdirSync(deep, { recursive: true });
  fs.writeFileSync(path.join(deep, 'a.js'), 'x');
  fs.writeFileSync(path.join(deep, 'readonly.txt'), 'x', { mode: 0o444 });
  const script = path.join(root, 'cleanup.ps1');
  fs.writeFileSync(script, '\uFEFF' + buildUninstallScript(dir, 999999, ''), 'utf8');

  const r = spawnSync('powershell.exe', [
    '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
    '-WindowStyle', 'Hidden', '-File', script
  ], { windowsHide: true, encoding: 'utf8' });
  assert.equal(r.status, 0, r.stderr || r.stdout);
  assert.equal(fs.existsSync(dir), false, '嵌套目录与只读文件应一并删除');
  fs.rmSync(root, { recursive: true, force: true });
});

test('卸载器仍以安装目录为工作目录时，空目录在占用解除后被删除', () => {
  // 复现真实时序：NSIS 卸载器的临时副本 CWD 指向安装目录，进程退出前目录删不掉。
  // 旧脚本固定重试 12 秒后放弃 → 残留空文件夹；新脚本应持续重试直到成功。
  const { root, dir } = makeFakeInstall();
  fs.rmSync(path.join(dir, 'resources'), { recursive: true, force: true });
  fs.unlinkSync(path.join(dir, 'AI 签到.exe'));

  const holder = spawn('powershell.exe', ['-NoProfile', '-Command', 'Start-Sleep -Seconds 6'], {
    cwd: dir,
    windowsHide: true,
    stdio: 'ignore'
  });

  const script = path.join(root, 'cleanup.ps1');
  fs.writeFileSync(script, '\uFEFF' + buildUninstallScript(dir, 999999, ''), 'utf8');

  const started = Date.now();
  const r = spawnSync('powershell.exe', [
    '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
    '-WindowStyle', 'Hidden', '-File', script
  ], { windowsHide: true, encoding: 'utf8', timeout: 180000 });
  const elapsed = Date.now() - started;
  try { holder.kill(); } catch (_) {}

  assert.equal(r.status, 0, r.stderr || r.stdout);
  assert.equal(fs.existsSync(dir), false, '占用解除后空目录应被删除');
  assert.ok(elapsed >= 3000, '应等待占用进程退出后再删除，实际耗时 ' + elapsed + 'ms');
  fs.rmSync(root, { recursive: true, force: true });
});
