#!/usr/bin/env python3
import importlib.util
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("validate-design.py")
spec = importlib.util.spec_from_file_location("validate_design", SCRIPT)
validator = importlib.util.module_from_spec(spec)
spec.loader.exec_module(validator)

VALID = """# 设计
## Context
系统已有账户服务。
## Goals / Non-Goals
**Goals:** 支持账户查询。
**Non-Goals:** 不修改登录流程。
## Decisions
复用账户服务，避免重复存储；备选方案是新建服务。
## Risks / Trade-offs
跨服务调用增加延迟。
## Stack 实现方案
### DDD 建模
#### 限界上下文与模型归属
```mermaid
flowchart LR
  subgraph account[账户]
    user[用户] -->|拥有| profile[资料]
  end
```
| 上下文 | 拥有的概念与数据 | 对外提供的能力 | 依赖的上下文 |
| --- | --- | --- | --- |
| 账户 | 用户 | 查询 | 无 |
#### 领域模型与不变量
| 领域元素 | 类型 | 职责 | 关键属性 | 关键不变量 |
| --- | --- | --- | --- | --- |
| 用户 | 聚合根 | 管理账户 | 标识 | 标识唯一 |
#### 应用用例与事务边界
| 命令 | 执行顺序 | 事务边界 | 失败结果 |
| --- | --- | --- | --- |
| 更新账户 | 校验、保存 | 一次提交 | 校验错误 |
#### 分层与代码落点
| 层 | 本次职责 | 代码位置 |
| --- | --- | --- |
| Domain | 用户模型 | `internal/domain` |
### 数据库表结构
| 表 | 字段 | 类型 | 主外键、空值与默认值 | 唯一约束、索引或关联 |
| --- | --- | --- | --- | --- |
| users | id | TEXT | 主键 | 唯一 |
### Module interface 与集成契约
| Interface 或方法 | 调用方与实现方 | 输入、输出与不变量 | 错误与兼容语义 | 实现位置 |
| --- | --- | --- | --- | --- |
| Find | 应用 → 仓储 | ID → 用户 | 未找到时返回错误 | `internal/repo` |
### 设计模式与代码落点
| 模式 | 解决的实现问题 | 参与角色与代码落点 | 验证方式 |
| --- | --- | --- | --- |
| 仓储 | 隔离持久化 | Repo | 接口替身测试 |
### 运行与发布实现
记录查询错误，部署按现有流程进行。
### 实施与验证约束
先实现仓储接口，再验证查询结果。
"""

HTTP = """### HTTP Interface 与功能契约
路径相对于 /api，使用现有认证。
| 方法与路径 | 访问 | 输入 → 成功结果 | 主要失败 |
| --- | --- | --- | --- |
| `GET /users` | 已认证 | 查询参数 → 200 用户列表 | 401 未认证 |
"""


class DesignValidationTest(unittest.TestCase):
    def test_valid_with_optional_http_present_or_absent(self):
        self.assertEqual(validator.validate(VALID), [])
        self.assertEqual(validator.validate(VALID.replace('### 设计模式与代码落点', HTTP + '### 设计模式与代码落点')), [])

    def test_headings_order_hierarchy_and_duplicates(self):
        text = VALID.replace('#### 领域模型与不变量', '### 领域模型与不变量')
        errors = validator.validate(text)
        self.assertTrue(any('缺少 #### 领域模型与不变量' in e for e in errors))
        text = VALID.replace('### 数据库表结构', '## 数据库表结构')
        self.assertTrue(any('缺少 ### 数据库表结构' in e for e in validator.validate(text)))
        text = VALID.replace('## Decisions', '## Decisions\n## Decisions')
        self.assertTrue(any('章节重复：Decisions' in e for e in validator.validate(text)))
        text = VALID.replace('## Context\n系统已有账户服务。\n', '') + '\n## Context\n系统已有账户服务。\n'
        self.assertTrue(any('章节顺序' in e for e in validator.validate(text)))

    def test_goals_and_comments(self):
        text = VALID.replace('**Goals:** 支持账户查询。', '**Goals:**\n<!-- 待填写 -->')
        self.assertTrue(any('Goals 不能为空' in e for e in validator.validate(text)))
        text = VALID.replace('**Non-Goals:** 不修改登录流程。', '')
        self.assertTrue(any('必须依次包含' in e for e in validator.validate(text)))
        text = VALID.replace('跨服务调用增加延迟。', '<!-- 风险 -->')
        self.assertTrue(any('Risks / Trade-offs 不能为空' in e for e in validator.validate(text)))

    def test_mermaid_block_required_in_correct_section(self):
        text = VALID.replace('```mermaid', '```text')
        self.assertTrue(any('Mermaid 代码块' in e for e in validator.validate(text)))
        text = VALID.replace('  subgraph account[账户]\n    user[用户] -->|拥有| profile[资料]\n  end\n', '').replace('flowchart LR\n', '')
        self.assertTrue(any('Mermaid 代码块' in e for e in validator.validate(text)))
        text = VALID.replace('```\n| 上下文', '| 上下文', 1)
        self.assertTrue(any('Mermaid 代码块' in e for e in validator.validate(text)))

    def test_tables_need_header_separator_and_non_placeholder_rows(self):
        text = VALID.replace('| --- | --- | --- | --- |\n| 账户 |', '| --- | --- | --- |\n| 账户 |', 1)
        self.assertTrue(any('分隔行' in e for e in validator.validate(text)))
        text = VALID.replace('| 账户 | 用户 | 查询 | 无 |', '| <名称> | 用户 | 查询 | 无 |')
        self.assertTrue(any('模板占位项' in e for e in validator.validate(text)))
        text = VALID.replace('| users | id | TEXT | 主键 | 唯一 |\n', '')
        self.assertTrue(any('表格至少需要一行' in e for e in validator.validate(text)))
        text = VALID.replace('| 用户 | 聚合根 | 管理账户 | 标识 | 标识唯一 |', '| 用户 | 聚合根 | 管理账户 | 标识 |')
        self.assertTrue(any('列数不正确' in e for e in validator.validate(text)))

    def test_code_blocks_cannot_supply_headings_or_table(self):
        text = VALID.replace('## Context\n系统已有账户服务。', '```md\n## Context\n系统已有账户服务。\n```')
        self.assertTrue(any('缺少 ## Context' in e for e in validator.validate(text)))

    def test_cli_exit_codes_and_default_path(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'design.md'
            path.write_text(VALID, encoding='utf-8')
            valid = subprocess.run([sys.executable, str(SCRIPT)], cwd=directory, capture_output=True, text=True)
            self.assertEqual(valid.returncode, 0, valid.stderr)
            path.write_text('', encoding='utf-8')
            invalid = subprocess.run([sys.executable, str(SCRIPT), str(path)], capture_output=True, text=True)
            self.assertEqual(invalid.returncode, 1)
            self.assertIn('校验失败', invalid.stderr)
            missing = subprocess.run([sys.executable, str(SCRIPT), str(path / 'missing')], capture_output=True, text=True)
            self.assertEqual(missing.returncode, 2)


if __name__ == '__main__':
    unittest.main()
