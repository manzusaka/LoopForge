#!/usr/bin/env python3
"""校验 requirement.md 的结构。用法：python3 scripts/validate-requirement.py [文件路径]。"""

import argparse
import re
import sys
from pathlib import Path


HEADING = re.compile(r"^ {0,3}(#{1,6})\s+(.+?)\s*#*\s*$")
STORY = re.compile(r"^\s*(?:[-*+]\s+)?(US-\d{3})\s*[:：]\s*(.*)$")
FIELD = re.compile(r"^\s*(?:[-*+]\s+)?(类型|场景/约束|图片/原型|图片说明|验收标准)\s*[:：]\s*(.*)$")
STEP = re.compile(r"^\s*[-*+]\s+\*\*(当|操作|那么|并且)\*\*\s*(.*)$")
PATH = re.compile(r"[a-z0-9]+(?:-[a-z0-9]+)*(?:/[a-z0-9]+(?:-[a-z0-9]+)*)*")


def visible_lines(text):
    # 注释和代码块中的示例不能充当实际章节或字段；保留行号。
    text = re.sub(r"<!--[\s\S]*?-->", lambda m: "\n" * m.group().count("\n"), text)
    lines, fence = [], None
    for line in text.splitlines():
        match = re.match(r"^ {0,3}(`{3,}|~{3,})", line)
        if match:
            marker = match.group(1)
            if fence is None:
                fence = (marker[0], len(marker))
            elif marker[0] == fence[0] and len(marker) >= fence[1] and not line[match.end():].strip():
                fence = None
            lines.append("")
        else:
            lines.append(line if fence is None else "")
    return lines


def validate(text):
    lines = visible_lines(text)
    errors = []

    def error(index, message):
        errors.append(f"第 {index + 1} 行：{message}")

    headings = []
    for index, line in enumerate(lines):
        match = HEADING.match(line)
        if match:
            headings.append((index, len(match.group(1)), match.group(2)))

    def section_end(position):
        index, level, _ = headings[position]
        return next((h[0] for h in headings[position + 1:] if h[1] <= level), len(lines))

    def content(start, end):
        return "\n".join(lines[start:end]).strip()

    def unique_heading(level, title):
        found = [i for i, h in enumerate(headings) if h[1:] == (level, title)]
        if len(found) != 1:
            error(headings[found[1]][0] if len(found) > 1 else 0,
                  f"需要且只能有一个 {'#' * level} {title}")
        return found[0] if found else None

    why = unique_heading(2, "Why")
    stories = unique_heading(2, "User story")
    capabilities = unique_heading(2, "Capabilities")
    new = unique_heading(3, "New Capabilities")
    modified = unique_heading(3, "Modified Capabilities")
    added = [i for i, h in enumerate(headings) if h[1:] == (2, "ADDED Requirements")]
    if not added:
        error(0, "缺少 ## ADDED Requirements")
    ordered = [p for p in (why, stories, capabilities, added[0] if added else None) if p is not None]
    if ordered != sorted(ordered):
        error(0, "章节顺序应为 Why、User story、Capabilities、ADDED Requirements")
    if why is not None and not content(headings[why][0] + 1, section_end(why)):
        error(headings[why][0], "Why 不能为空")
    if capabilities is not None:
        cap_start, cap_end = headings[capabilities][0], section_end(capabilities)
        for p, name in ((new, "New Capabilities"), (modified, "Modified Capabilities")):
            if p is not None and not cap_start < headings[p][0] < cap_end:
                error(headings[p][0], f"{name} 必须位于 Capabilities 内")
        if new is not None and modified is not None and new > modified:
            error(headings[modified][0], "New Capabilities 应位于 Modified Capabilities 之前")

    if stories is not None:
        start, end = headings[stories][0] + 1, section_end(stories)
        entries = [(i, STORY.match(lines[i])) for i in range(start, end) if STORY.match(lines[i])]
        if not entries:
            error(start - 1, "至少需要一个 US-001 格式的用户故事")
        seen = set()
        for n, (index, match) in enumerate(entries):
            story_id, description = match.groups()
            if story_id in seen:
                error(index, f"用户故事编号重复：{story_id}")
            seen.add(story_id)
            if not description.strip():
                error(index, f"{story_id} 缺少故事描述")
            stop = entries[n + 1][0] if n + 1 < len(entries) else end
            fields = {}
            current = None
            for i in range(index + 1, stop):
                field = FIELD.match(lines[i])
                if field:
                    current, value = field.groups()
                    if current in fields:
                        error(i, f"{story_id} 的 {current} 重复")
                    fields[current] = [i, value.strip()]
                elif current and lines[i].strip():
                    fields[current][1] += " " + lines[i].strip()
            for name in ("类型", "场景/约束", "图片/原型", "图片说明", "验收标准"):
                if name not in fields:
                    error(index, f"{story_id} 缺少字段：{name}")
                elif name in ("类型", "场景/约束", "验收标准") and not fields[name][1].strip():
                    error(fields[name][0], f"{story_id} 的 {name} 不能为空")
            if "类型" in fields and fields["类型"][1].strip() not in ("功能新增", "新增", "修改", "功能修改", "删除", "功能删除"):
                error(fields["类型"][0], f"{story_id} 的类型应为新增、修改或删除（可带“功能”前缀）")

    capability_items = 0
    for position in (new, modified):
        if position is not None:
            for line in lines[headings[position][0] + 1:section_end(position)]:
                item = re.match(r"^\s*[-*+]\s+(.+?)\s*$", line)
                if item and item.group(1).strip() not in ("无", "暂无", "不适用"):
                    capability_items += 1
    if len(added) < capability_items:
        error(0, "每项能力都需要单独的 ## ADDED Requirements 章节")

    if new is not None:
        for i in range(headings[new][0] + 1, section_end(new)):
            item = re.match(r"^\s*[-*+]\s+(.+?)\s*$", lines[i])
            if not item:
                continue
            value = item.group(1).strip()
            if value in ("无", "暂无", "不适用"):
                continue
            path = value.split("`", 2)[1] if value.startswith("`") and value.count("`") >= 2 else re.split(r"\s|[:：]", value, maxsplit=1)[0]
            if not PATH.fullmatch(path):
                error(i, "新增能力路径必须使用 kebab-case，路径片段可用 / 分隔")

    for added_pos in added:
        start, end = headings[added_pos][0], section_end(added_pos)
        requirements = [p for p, h in enumerate(headings) if start < h[0] < end and h[1] == 3 and h[2].startswith("Requirement:")]
        if not requirements:
            error(start, "ADDED Requirements 至少需要一个 ### Requirement: 名称")
        for req in requirements:
            index, _, title = headings[req]
            if not title[len("Requirement:"):].strip():
                error(index, "Requirement 名称不能为空")
            req_end = section_end(req)
            first_child = next((h[0] for h in headings[req + 1:] if h[0] < req_end), req_end)
            if not content(index + 1, first_child):
                error(index, "Requirement 缺少需求描述")
            scenarios = [p for p, h in enumerate(headings) if index < h[0] < req_end and h[1] == 4 and h[2].startswith("Scenario:")]
            if not scenarios:
                error(index, "Requirement 至少需要一个 #### Scenario: 名称")
            for scenario in scenarios:
                s_index, _, s_title = headings[scenario]
                if not s_title[len("Scenario:"):].strip():
                    error(s_index, "Scenario 名称不能为空")
                steps = []
                for i in range(s_index + 1, section_end(scenario)):
                    match = STEP.match(lines[i])
                    if match:
                        steps.append((i, match.group(1), match.group(2).strip()))
                names = [step[1] for step in steps]
                if names not in (["当", "操作", "那么"], ["当", "操作", "那么", "并且"]):
                    error(s_index, "Scenario 必须依次包含 - **当**、- **操作**、- **那么**，可选 - **并且**")
                for i, name, value in steps:
                    if not value:
                        error(i, f"Scenario 的 {name} 不能为空")
    return errors


def main():
    parser = argparse.ArgumentParser(description="校验 requirement.md 的格式和必填内容")
    parser.add_argument("file", nargs="?", type=Path, default=Path("requirement.md"), help="待校验文件，默认为当前目录的 requirement.md")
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
