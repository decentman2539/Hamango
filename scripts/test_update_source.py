"""Exercise the real source installer against a local, tagged Git repository."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from update_guard import Source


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
            stub("systemctl", 'case "$*" in *MainPID*) echo "$PPID" ;; *) exit 0 ;; esac\n')
            env = dict(FAIL="", PATH=tmp + os.pathsep + os.environ["PATH"],
                       GIT_CONFIG_COUNT="1", GIT_CONFIG_KEY_0=f"url.{repo.as_uri()}.insteadOf",
                       GIT_CONFIG_VALUE_0="https://github.com/decentman2539/Hamango.git")
            source = Source(root, "fixture.service")
            self.addCleanup(os.chdir, Path.cwd())
            os.chdir(old)
            with patch.dict(os.environ, env):
                with self.assertRaises(ValueError):
                    source.prepare("1.7.2")
                with patch.dict(os.environ, FAIL="build"), self.assertRaises(subprocess.CalledProcessError):
                    source.prepare("1.7.1")
                self.assertFalse(list(root.glob("release-*")))
                previous, ready = source.prepare("1.7.1")
                self.assertEqual(previous, old)
                self.assertEqual(link.resolve(), old)
                source.start(ready)
            self.assertEqual(link.resolve(), ready)
            self.assertTrue((link / ".local/hamango").is_file())
            self.assertEqual((link / "web/dist/index.html").read_text().strip(), "new")
            self.assertTrue(old.is_dir())


if __name__ == "__main__":
    unittest.main()
