#!/usr/bin/env python3
import importlib.util
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("validate-requirement.py")
spec = importlib.util.spec_from_file_location("validate_requirement", SCRIPT)
validator = importlib.util.module_from_spec(spec)
spec.loader.exec_module(validator)

VALID = """# 需求
## Why
减少用户登录时间。
## User story
US-001：用户希望在登录时使用已有凭据。
类型：功能新增
场景/约束：用户已经注册。
图片/原型：
图片说明：
验收标准：凭据正确时登录成功，错误时提示失败。
## Capabilities
### New Capabilities
- `identity/user-auth`: 登录能力
### Modified Capabilities
无
## ADDED Requirements
### Requirement: 登录
用户可以使用凭据登录。
#### Scenario: 登录成功
- **当** 用户已经注册
- **操作** 输入凭据 → 点击登录
- **那么** 进入首页
- **并且** 显示用户名
"""


class RequirementValidationTest(unittest.TestCase):
    def test_valid_and_optional_assertion(self):
        self.assertEqual(validator.validate(VALID), [])
        self.assertEqual(validator.validate(VALID.replace('- **并且** 显示用户名\n', '')), [])

    def test_missing_sections_and_placeholders(self):
        errors = validator.validate(VALID.replace('减少用户登录时间。', '<!-- 待填写 -->').replace('## User story', '## 用户故事'))
        self.assertTrue(any('Why 不能为空' in e for e in errors))
        self.assertTrue(any('User story' in e for e in errors))

    def test_story_fields_and_duplicate_ids(self):
        text = VALID.replace('类型：功能新增', '类型：重构').replace('验收标准：凭据正确时登录成功，错误时提示失败。', '')
        text = text.replace('## Capabilities', 'US-001：另一个故事\n## Capabilities')
        errors = validator.validate(text)
        self.assertTrue(any('类型应为' in e for e in errors))
        self.assertTrue(any('缺少字段：验收标准' in e for e in errors))
        self.assertTrue(any('编号重复' in e for e in errors))

    def test_capability_path_and_scenario(self):
        text = VALID.replace('identity/user-auth', 'identity/UserAuth').replace('- **操作** 输入凭据 → 点击登录', '- **操作**')
        errors = validator.validate(text)
        self.assertTrue(any('kebab-case' in e for e in errors))
        self.assertTrue(any('操作 不能为空' in e for e in errors))
        errors = validator.validate(VALID.replace('- **那么** 进入首页\n', ''))
        self.assertTrue(any('必须依次包含' in e for e in errors))

    def test_each_listed_capability_needs_its_own_added_section(self):
        text = VALID.replace('### Modified Capabilities\n无', '### Modified Capabilities\n- existing-auth：调整登录行为')
        self.assertTrue(any('每项能力都需要单独' in e for e in validator.validate(text)))
        text += '\n## ADDED Requirements\n### Requirement: 修改登录\n调整登录行为。\n#### Scenario: 完成\n- **当** 已登录\n- **操作** 查看首页\n- **那么** 显示结果\n'
        self.assertEqual(validator.validate(text), [])

    def test_nested_and_fenced_headings_do_not_satisfy_structure(self):
        text = VALID.replace('## ADDED Requirements', '```md\n## ADDED Requirements\n```')
        self.assertTrue(any('缺少 ## ADDED Requirements' in e for e in validator.validate(text)))
        text = VALID.replace('### New Capabilities', '## New Capabilities')
        self.assertTrue(any('### New Capabilities' in e for e in validator.validate(text)))

    def test_multiple_requirements_and_command_exit_codes(self):
        text = VALID + '\n## ADDED Requirements\n### Requirement: 退出\n用户可以退出。\n#### Scenario: 退出成功\n- **当** 用户已登录\n- **操作** 点击退出\n- **那么** 返回登录页\n'
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'requirement.md'
            path.write_text(text, encoding='utf-8')
            valid = subprocess.run([sys.executable, str(SCRIPT), str(path)], capture_output=True, text=True)
            self.assertEqual(valid.returncode, 0, valid.stderr)
            path.write_text('', encoding='utf-8')
            invalid = subprocess.run([sys.executable, str(SCRIPT), str(path)], capture_output=True, text=True)
            self.assertEqual(invalid.returncode, 1)
            self.assertIn('校验失败', invalid.stderr)
            missing = subprocess.run([sys.executable, str(SCRIPT), str(path / 'missing')], capture_output=True, text=True)
            self.assertEqual(missing.returncode, 2)


if __name__ == '__main__':
    unittest.main()
