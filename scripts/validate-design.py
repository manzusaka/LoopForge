#!/usr/bin/env python3
"""校验 design.md 的结构。用法：python3 scripts/validate-design.py [文件路径]。"""

import argparse
import re
import sys
from pathlib import Path


HEADINGS = [
    (2, "Context", None),
    (2, "Goals / Non-Goals", None),
    (2, "Decisions", None),
    (2, "Risks / Trade-offs", None),
    (2, "Stack 实现方案", None),
    (3, "DDD 建模", "Stack 实现方案"),
    (4, "限界上下文与模型归属", "DDD 建模"),
    (4, "领域模型与不变量", "DDD 建模"),
    (4, "应用用例与事务边界", "DDD 建模"),
    (4, "分层与代码落点", "DDD 建模"),
    (3, "数据库表结构", "Stack 实现方案"),
    (3, "Module interface 与集成契约", "Stack 实现方案"),
    (3, "HTTP Interface 与功能契约", "Stack 实现方案"),  # 仅涉及 HTTP 时要求
    (3, "设计模式与代码落点", "Stack 实现方案"),
    (3, "运行与发布实现", "Stack 实现方案"),
    (3, "实施与验证约束", "Stack 实现方案"),
]
OPTIONAL = "HTTP Interface 与功能契约"
TABLES = {
    "限界上下文与模型归属": ["上下文", "拥有的概念与数据", "对外提供的能力", "依赖的上下文"],
    "领域模型与不变量": ["领域元素", "类型", "职责", "关键属性", "关键不变量"],
    "应用用例与事务边界": ["命令", "执行顺序", "事务边界", "失败结果"],
    "分层与代码落点": ["层", "本次职责", "代码位置"],
    "数据库表结构": ["表", "字段", "类型", "主外键、空值与默认值", "唯一约束、索引或关联"],
    "Module interface 与集成契约": ["Interface 或方法", "调用方与实现方", "输入、输出与不变量", "错误与兼容语义", "实现位置"],
    OPTIONAL: ["方法与路径", "访问", "输入 → 成功结果", "主要失败"],
    "设计模式与代码落点": ["模式", "解决的实现问题", "参与角色与代码落点", "验证方式"],
}
HEADING = re.compile(r"^ {0,3}(#{1,6})\s+(.+?)\s*#*\s*$")
PLACEHOLDER = re.compile(r"^(?:<[^<>]+>|\[[^\[\]]+\]|待补充|待完善|待定|TBD|TODO|FIXME)$", re.IGNORECASE)


def parse_lines(text):
    # 去除注释和围栏代码中的结构标记，保留行号；单独保留 Mermaid 代码块。
    text = re.sub(r"<!--[\s\S]*?-->", lambda m: "\n" * m.group().count("\n"), text)
    visible, diagrams = [], []
    fence = None
    for index, line in enumerate(text.splitlines()):
        marker = re.match(r"^ {0,3}(`{3,}|~{3,})(.*)$", line)
        if fence is None and marker:
            token, info = marker.groups()
            fence = (token[0], len(token), index, info.strip(), [])
            visible.append("")
        elif fence is not None:
            if marker and marker.group(1)[0] == fence[0] and len(marker.group(1)) >= fence[1] and not marker.group(2).strip():
                if fence[3].lower() == "mermaid":
                    diagrams.append((fence[2], index, fence[4]))
                fence = None
            else:
                fence[4].append(line)
            visible.append("")
        else:
            visible.append(line)
    return visible, diagrams


def cells(line):
    # 表格中的转义竖线和代码内竖线不是列分隔符。
    line = line.strip()
    if not line.startswith("|"):
        return None
    parts, part, escaped, code = [], "", False, False
    for char in line[1:]:
        if escaped:
            part += char
            escaped = False
        elif char == "\\":
            part += char
            escaped = True
        elif char == "`":
            part += char
            code = not code
        elif char == "|" and not code:
            parts.append(part.strip())
            part = ""
        else:
            part += char
    if part.strip():
        parts.append(part.strip())
    return parts


def meaningful(value):
    value = value.strip().strip("`*_ ")
    return bool(value) and not PLACEHOLDER.fullmatch(value)


def validate(text):
    lines, diagrams = parse_lines(text)
    errors = []
    headings = []
    for index, line in enumerate(lines):
        match = HEADING.match(line)
        if match:
            headings.append((index, len(match.group(1)), match.group(2)))

    def error(index, message):
        errors.append(f"第 {index + 1} 行：{message}")

    def end(position):
        _, level, _ = headings[position]
        return next((h[0] for h in headings[position + 1:] if h[1] <= level), len(lines))

    positions = {}
    for level, title, parent in HEADINGS:
        found = [p for p, h in enumerate(headings) if h[1:] == (level, title)]
        if not found:
            if title != OPTIONAL:
                error(0, f"缺少 {'#' * level} {title}")
            continue
        if len(found) > 1:
            error(headings[found[1]][0], f"章节重复：{title}")
        positions[title] = found[0]
        if parent in positions:
            parent_pos = positions[parent]
            if not headings[parent_pos][0] < headings[found[0]][0] < end(parent_pos):
                error(headings[found[0]][0], f"{title} 必须位于 {parent} 内")
    ordered = [positions[title] for _, title, _ in HEADINGS if title in positions]
    if ordered != sorted(ordered):
        error(0, "章节顺序与模板不一致")

    for title in ("Context", "Decisions", "Risks / Trade-offs", "运行与发布实现", "实施与验证约束"):
        if title in positions:
            pos = positions[title]
            if not any(meaningful(line) for line in lines[headings[pos][0] + 1:end(pos)]):
                error(headings[pos][0], f"{title} 不能为空")

    if "Goals / Non-Goals" in positions:
        pos = positions["Goals / Non-Goals"]
        start, stop = headings[pos][0] + 1, end(pos)
        labels = []
        for i in range(start, stop):
            match = re.match(r"^\s*\*\*(Goals|Non-Goals):\*\*\s*(.*)$", lines[i])
            if match:
                labels.append((i, match.group(1), match.group(2)))
        if [item[1] for item in labels] != ["Goals", "Non-Goals"]:
            error(start - 1, "必须依次包含 **Goals:** 和 **Non-Goals:**")
        else:
            for n, (index, name, inline) in enumerate(labels):
                label_end = labels[n + 1][0] if n + 1 < len(labels) else stop
                if not meaningful(inline) and not any(meaningful(line) for line in lines[index + 1:label_end]):
                    error(index, f"{name} 不能为空")

    for title, expected in TABLES.items():
        if title not in positions:
            continue
        pos = positions[title]
        start, stop = headings[pos][0] + 1, end(pos)
        table = next((i for i in range(start, stop) if cells(lines[i]) == expected), None)
        if table is None:
            error(start - 1, f"{title} 缺少表格或表头不符合模板：{' | '.join(expected)}")
            continue
        separator = cells(lines[table + 1]) if table + 1 < stop else None
        if separator is None or len(separator) != len(expected) or not all(re.fullmatch(r":?-{3,}:?", item) for item in separator):
            error(table, f"{title} 表格缺少有效的 Markdown 分隔行")
            continue
        rows = []
        for i in range(table + 2, stop):
            row = cells(lines[i])
            if row is None:
                break
            rows.append((i, row))
        if not rows:
            error(table, f"{title} 表格至少需要一行内容")
        for index, row in rows:
            if len(row) != len(expected) or not all(meaningful(cell) for cell in row):
                error(index, f"{title} 表格的列数不正确，或存在空值、模板占位项")

    if "限界上下文与模型归属" in positions:
        pos = positions["限界上下文与模型归属"]
        start, stop = headings[pos][0], end(pos)
        if not any(start < first < last < stop and any(line.strip() and not line.strip().startswith("%%") for line in body)
                   for first, last, body in diagrams):
            error(start, "限界上下文与模型归属需要非空且闭合的 Mermaid 代码块")
    return errors


def main():
    parser = argparse.ArgumentParser(description="校验 design.md 的格式和必填内容")
    parser.add_argument("file", nargs="?", type=Path, default=Path("design.md"), help="待校验文件，默认为当前目录的 design.md")
    args = parser.parse_args()
    try:
        text = args.file.read_text(encoding="utf-8")
    except (OSError, UnicodeError) as exc:
        print(f"无法读取 {args.file}：{exc}", file=sys.stderr)
        return 2
    errors = validate(text)
    if errors:
        print(f"校验失败：{args.file}", file=sys.stderr)
        for message in errors:
            print(f"- {message}", file=sys.stderr)
        return 1
    print(f"校验通过：{args.file}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
