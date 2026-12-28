"""Exercise the real source installer against a local, tagged Git repository."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class SourceUpdateTest(unittest.TestCase):
    def test_switch_only_after_build(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            old = root / "old"
            old.mkdir()
            link = root / "current"
            link.symlink_to(old)
            repo = root / "repo"
            repo.mkdir()
            (repo / "scripts").mkdir()
            (repo / "VERSION").write_text("1.7.1\n")
            (repo / "scripts/build-local.sh").write_text(
                'set -e\nmkdir -p .local\ntouch .local/hamango\nchmod +x .local/hamango\n')
            (repo / "scripts/update-source.sh").write_text("fixture")
            def git(*args):
                subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True)
            git("init")
            git("add", ".")
            git("-c", "user.name=fixture", "-c", "user.email=test@example.test", "commit", "-m", "fixture")
            git("-c", "user.name=fixture", "-c", "user.email=test@example.test", "tag", "-a", "v1.7.1", "-m", "release")
            git("tag", "v1.7.2")
            def stub(name, body):
                program = root / name
                program.write_text("#!/bin/sh\nset -eu\n" + body)
                program.chmod(0o700)
            stub("npm", 'test "$FAIL" != build || exit 1\nmkdir -p web/dist\necho new > web/dist/index.html\n')
            stub("systemctl", """case "$*" in
                *MainPID*) ps -o ppid= -p "$PPID" | tr -d ' ' ;;
                *Restart*) if test "$FAIL" = restart; then echo no; else echo always; fi ;;
                *) exit 1 ;;
            esac
""")
            env = dict(os.environ, HAMANGO_UPDATE_ROOT=tmp, PATH=tmp + os.pathsep + os.environ["PATH"],
                       GIT_CONFIG_COUNT="1", GIT_CONFIG_KEY_0=f"url.{repo.as_uri()}.insteadOf",
                       GIT_CONFIG_VALUE_0="https://github.com/decentman2539/Hamango.git")
            script = Path(__file__).resolve().with_name("update-source.sh")
            def run(version, failure=""):
                return subprocess.run(["sh", str(script), version], cwd=old, env=dict(env, FAIL=failure),
                                      capture_output=True, timeout=10).returncode
            for version, failure in [("1.7.2", ""), ("1.7.1", "build"), ("1.7.1", "restart")]:
                self.assertNotEqual(run(version, failure), 0)
                self.assertEqual(link.resolve(), old)
                self.assertFalse(list(root.glob(".build.*")))
            self.assertEqual(run("1.7.1"), 0)
            self.assertFalse(list(root.glob(".build.*")))
            self.assertTrue((link / ".local/hamango").is_file())
            self.assertEqual((link / "web/dist/index.html").read_text().strip(), "new")
            self.assertTrue(old.is_dir())


if __name__ == "__main__":
    unittest.main()
