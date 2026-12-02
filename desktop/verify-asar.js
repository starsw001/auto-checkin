// 打包后自检：确认 asar 里确实包含运行所需的文件。
// 之前漏掉 web-sites.js 导致启动直接崩在「Cannot find module」，这里做硬校验。
const asar = require('@electron/asar');
const path = require('path');
const fs = require('fs');

const outDir = process.argv[2] || path.join(__dirname, 'dist');
const asarPath = path.join(outDir, 'win-unpacked', 'resources', 'app.asar');

if (!fs.existsSync(asarPath)) {
  console.error('[verify-asar] 找不到 asar: ' + asarPath);
  process.exit(1);
}

const files = asar.listPackage(asarPath);
const required = ['\\main.js', '\\preload.js', '\\uninstall-helper.js', '\\renderer\\app.js'];
const missing = required.filter((f) => !files.includes(f));

if (missing.length) {
  console.error('[verify-asar] asar 缺少必需文件: ' + missing.join(', '));
  console.error('[verify-asar] 实际内容: ' + JSON.stringify(files));
  process.exit(1);
}

// main.js 里的本地 require 必须都有对应文件，防止再次漏打包。
const mainSrc = fs.readFileSync(path.join(__dirname, 'main.js'), 'utf8');
const localRequires = [...mainSrc.matchAll(/require\(['"]\.\/([^'"]+)['"]\)/g)].map((m) => m[1]);
for (const rel of localRequires) {
  const target = '\\' + rel.replace(/\//g, '\\');
  const hit = files.some((f) => f === target || f === target + '.js');
  if (!hit) {
    console.error('[verify-asar] main.js 依赖的本地模块未打进包: ./' + rel);
    process.exit(1);
  }
}

console.log('[verify-asar] OK：' + required.join(', '));
