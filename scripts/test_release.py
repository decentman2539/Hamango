import re
import unittest
from pathlib import Path

from release import release_notes, should_publish, validate_notes, version_key


class ReleaseTest(unittest.TestCase):
    def test_only_new_main_versions(self):
        self.assertTrue(should_publish("1.10.0", ["v1.9.9", "v0.1.2"]))
        self.assertFalse(should_publish("1.10.0", ["v1.10.0", "v1.9.9"]))
        self.assertFalse(should_publish("1.9.10", ["v1.10.0"]))
        for invalid in ["1.1.0-dev.2", "1.1", "01.1.0", "v1.1.0"]:
            with self.assertRaises(ValueError):
                should_publish(invalid, [])

    def test_exact_section_only(self):
        changes = "## 1.1.0\n\n新功能\n\n### 升级\n说明\n\n## [1.0.0](url) · 日期\n旧版\n"
        self.assertEqual(release_notes("1.1.0", changes), "新功能\n\n### 升级\n说明")
        for bad in ["## 1.1.01\n错误", "## 1.1.0\n\n## 1.0.0\n旧版", changes + changes]:
            with self.assertRaises(ValueError):
                release_notes("1.1.0", bad)

    def test_reader_facing_notes(self):
        validate_notes("### 问题修复\n\n- 修复封面显示异常。")
        for bad in ["", "- 没有分组", "### 空分组", "### 空分组\n### 修复\n- 内容",
                    "### 修复\n大段正文", "### 修复\n- " + "很长" * 70]:
            with self.assertRaises(ValueError, msg=bad):
                validate_notes(bad)

    def test_public_history(self):
        root = Path(__file__).resolve().parents[1]
        version = (root / "VERSION").read_text().strip()
        changes = (root / "CHANGELOG.md").read_text()
        versions = re.findall(r"^## (\S+)$", changes.partition("## 开发记录")[0], re.MULTILINE)
        self.assertEqual(versions[0], version)
        self.assertEqual(versions, sorted(set(versions), key=version_key, reverse=True))
        for number in versions:
            validate_notes(release_notes(number, changes))


if __name__ == "__main__":
    unittest.main()
