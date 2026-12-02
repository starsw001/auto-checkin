#!/usr/bin/env python3
"""把 Markdown 转成适合打印/分享的 PDF（Windows，依赖系统自带 Edge）。

用法：
    python tools/md2pdf.py 输入.md 输出.pdf ["文档标题"]

为什么自己写转换：本机没有 pandoc/wkhtmltopdf，而 Edge 自带 headless 打印。
只实现本项目说明文档用到的语法：标题、段落、引用、无序列表、表格、
粗体、行内代码、链接、分隔线——足够，且不引入额外依赖。
"""
import html
import os
import re
import subprocess
import sys
import tempfile

EDGE_CANDIDATES = [
    r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
    r"C:\Program Files\Microsoft\Edge\Application\msedge.exe",
]

CSS = """
@page { size: A4; margin: 18mm 16mm 18mm 16mm; }
* { box-sizing: border-box; }
body {
  font-family: "Microsoft YaHei", "PingFang SC", "Segoe UI", sans-serif;
  font-size: 10.5pt; line-height: 1.75; color: #1f2328;
  margin: 0; padding: 0;
}
h1 { font-size: 21pt; margin: 0 0 10pt; padding-bottom: 8pt; border-bottom: 2px solid #d0d7de; }
h2 { font-size: 15pt; margin: 20pt 0 8pt; padding-left: 8pt; border-left: 4px solid #2f6feb; }
h3 { font-size: 12.5pt; margin: 14pt 0 6pt; color: #24292f; }
p { margin: 6pt 0; }
strong { font-weight: 600; }
code {
  font-family: Consolas, "Courier New", monospace; font-size: 9.3pt;
  background: #f3f4f6; padding: 1pt 3pt; border-radius: 3px; color: #b31d28;
}
blockquote {
  margin: 8pt 0; padding: 7pt 10pt; background: #f6f8fa;
  border-left: 3px solid #8c959f; color: #444c56; font-size: 10pt;
}
ul { margin: 6pt 0 6pt 0; padding-left: 18pt; }
li { margin: 3pt 0; }
table { border-collapse: collapse; width: 100%; margin: 8pt 0; font-size: 9.6pt; }
th, td { border: 1px solid #d0d7de; padding: 5pt 7pt; text-align: left; vertical-align: top; }
th { background: #f0f3f7; font-weight: 600; }
tr:nth-child(even) td { background: #fafbfc; }
hr { border: none; border-top: 1px solid #d0d7de; margin: 16pt 0; }
em { color: #57606a; }
a { color: #2f6feb; text-decoration: none; }
table, tr, li { page-break-inside: avoid; }
h1, h2, h3 { page-break-after: avoid; }
"""


def inline(text: str) -> str:
    """处理行内语法（先转义，再替换，避免破坏标签）。"""
    out = html.escape(text, quote=False)
    out = re.sub(r"\*\*(.+?)\*\*", r"<strong>\1</strong>", out)
    out = re.sub(r"`([^`]+)`", r"<code>\1</code>", out)
    out = re.sub(r"(?<![\w*])\*([^*\n]+)\*(?![\w*])", r"<em>\1</em>", out)
    out = re.sub(r"\[([^\]]+)\]\((https?://[^)\s]+)\)", r'<a href="\2">\1</a>', out)
    # 裸链接（不在已有 a 标签里的）简单处理：只匹配行首/空白后的 http
    out = re.sub(r"(^|\s)(https?://[^\s<]+)", r'\1<a href="\2">\2</a>', out)
    return out


def is_table_sep(line: str) -> bool:
    s = line.strip()
    return bool(s) and set(s) <= set("|-: ") and "-" in s


def convert(md: str) -> str:
    lines = md.splitlines()
    out = []
    i = 0
    n = len(lines)
    while i < n:
        line = lines[i]
        stripped = line.strip()

        if not stripped:
            i += 1
            continue

        if stripped.startswith("```"):
            i += 1
            buf = []
            while i < n and not lines[i].strip().startswith("```"):
                buf.append(lines[i])
                i += 1
            i += 1
            out.append("<pre><code>" + html.escape("\n".join(buf)) + "</code></pre>")
            continue

        m = re.match(r"^(#{1,4})\s+(.*)$", stripped)
        if m:
            level = len(m.group(1))
            out.append(f"<h{level}>{inline(m.group(2))}</h{level}>")
            i += 1
            continue

        if stripped in ("---", "***", "___"):
            out.append("<hr>")
            i += 1
            continue

        if stripped.startswith(">"):
            buf = []
            while i < n and lines[i].strip().startswith(">"):
                buf.append(lines[i].strip().lstrip(">").strip())
                i += 1
            out.append("<blockquote>" + inline(" ".join(buf)) + "</blockquote>")
            continue

        if stripped.startswith("|") and i + 1 < n and is_table_sep(lines[i + 1]):
            header = [c.strip() for c in stripped.strip("|").split("|")]
            i += 2
            rows = []
            while i < n and lines[i].strip().startswith("|"):
                rows.append([c.strip() for c in lines[i].strip().strip("|").split("|")])
                i += 1
            t = ["<table><thead><tr>"]
            t += [f"<th>{inline(h)}</th>" for h in header]
            t.append("</tr></thead><tbody>")
            for r in rows:
                t.append("<tr>" + "".join(f"<td>{inline(c)}</td>" for c in r) + "</tr>")
            t.append("</tbody></table>")
            out.append("".join(t))
            continue

        if re.match(r"^[-*+]\s+", stripped):
            items = []
            while i < n and re.match(r"^[-*+]\s+", lines[i].strip()):
                items.append(re.sub(r"^[-*+]\s+", "", lines[i].strip()))
                i += 1
            out.append("<ul>" + "".join(f"<li>{inline(x)}</li>" for x in items) + "</ul>")
            continue

        # 普通段落：吃到空行或下一个结构行
        buf = []
        while i < n:
            s = lines[i].strip()
            if not s or s.startswith(("#", ">", "|", "```")) or re.match(r"^[-*+]\s+", s) or s in ("---", "***", "___"):
                break
            buf.append(s)
            i += 1
        out.append("<p>" + inline(" ".join(buf)) + "</p>")

    return "\n".join(out)


def build_html(title: str, body: str) -> str:
    return (
        "<!DOCTYPE html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\">"
        f"<title>{html.escape(title)}</title><style>{CSS}</style></head>"
        f"<body>{body}</body></html>"
    )


def find_edge() -> str:
    for p in EDGE_CANDIDATES:
        if os.path.exists(p):
            return p
    raise SystemExit("未找到 Microsoft Edge，无法生成 PDF")


def main() -> None:
    if len(sys.argv) < 3:
        raise SystemExit("用法：python tools/md2pdf.py 输入.md 输出.pdf [标题]")
    src, dst = sys.argv[1], sys.argv[2]
    title = sys.argv[3] if len(sys.argv) > 3 else os.path.splitext(os.path.basename(src))[0]

    with open(src, "r", encoding="utf-8") as f:
        md = f.read()
    page = build_html(title, convert(md))

    tmpdir = tempfile.mkdtemp(prefix="md2pdf-")
    html_path = os.path.join(tmpdir, "doc.html")
    with open(html_path, "w", encoding="utf-8") as f:
        f.write(page)

    out_abs = os.path.abspath(dst)
    profile = os.path.join(tmpdir, "profile")
    cmd = [
        find_edge(),
        "--headless=new",
        "--disable-gpu",
        "--no-first-run",
        f"--user-data-dir={profile}",
        "--no-pdf-header-footer",
        f"--print-to-pdf={out_abs}",
        "file:///" + html_path.replace("\\", "/"),
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    if not os.path.exists(out_abs):
        raise SystemExit("PDF 生成失败：\n" + (proc.stderr or proc.stdout or "")[:800])
    size = os.path.getsize(out_abs)
    with open(out_abs, "rb") as f:
        data = f.read()
    pages = data.count(b"/Type /Page") - data.count(b"/Type /Pages")
    print(f"OK {dst}  {size/1024:.0f} KB  pages≈{max(pages,0)}")


if __name__ == "__main__":
    main()
