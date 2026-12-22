import unittest

from release import release_notes, should_publish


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


if __name__ == "__main__":
    unittest.main()
