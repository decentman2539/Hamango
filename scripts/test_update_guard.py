"""Isolated deployment and SQLite recovery tests."""
import json
import socket
import sqlite3
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from update_guard import Guard


class Deployment:
    mode = "source"

    def __init__(self, database):
        self.database = database
        self.events = []
        self.active = "old"

    def prepare(self, version):
        self.events.append("prepare")
        return "old", "new"

    def stop(self):
        self.events.append("stop")

    def start(self, release):
        self.events.append("start " + release)
        self.active = release
        if release == "new":
            with sqlite3.connect(self.database) as db:
                db.execute("DROP TABLE progress")


class GuardTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.database = self.root / "catalog.sqlite"
        with sqlite3.connect(self.database) as db:
            db.execute("CREATE TABLE progress(page INTEGER)")
            db.execute("INSERT INTO progress VALUES(17)")
        db.close()
        self.deploy = Deployment(self.database)
        self.port = socket.socket()
        self.addCleanup(self.port.close)
        self.port.bind(("127.0.0.1", 0))
        url = "http://127.0.0.1:" + str(self.port.getsockname()[1])
        self.guard = Guard(self.root / "control", self.database, url, self.deploy)
        self.guard.probe = lambda: "1.6.1"
        self.guard.interval = 0.01

    def status(self):
        return json.loads((self.guard.control / "status.json").read_text())["state"]

    def test_wrong_version_restores_program_and_progress(self):
        self.guard.timeout = 0.05
        self.guard.install("1.7.0")
        self.assertEqual(self.status(), "rolled_back")
        self.assertEqual(self.deploy.events, ["prepare", "stop", "start new", "stop", "start old"])
        with sqlite3.connect(self.database) as db:
            self.assertEqual(db.execute("SELECT page FROM progress").fetchone(), (17,))

    def test_success_retains_snapshot(self):
        self.guard.probe = lambda: "1.7.0" if self.deploy.active == "new" else "1.6.1"
        self.guard.install("1.7.0")
        self.assertEqual(self.status(), "succeeded")
        self.assertEqual(self.deploy.active, "new")
        self.assertEqual(self.guard.snapshot.stat().st_mode & 0o777, 0o600)
        with sqlite3.connect(self.guard.snapshot) as db:
            self.assertEqual(db.execute("SELECT page FROM progress").fetchone(), (17,))

    def test_stop_must_release_the_service_port_before_snapshot(self):
        self.port.listen()
        self.guard.timeout = 0.03
        self.guard.install("1.7.0")
        self.assertFalse(self.guard.snapshot.exists())
        self.assertNotIn("start new", self.deploy.events)

    def test_failure_before_switch(self):
        with patch.object(self.deploy, "prepare", side_effect=RuntimeError):
            self.guard.install("1.7.0")
        self.assertEqual(self.status(), "failed")
        self.assertEqual(self.deploy.events, [])
        with patch.object(self.guard, "backup", side_effect=OSError):
            self.guard.install("1.7.0")
        self.assertEqual(self.status(), "failed")
        self.assertEqual(self.deploy.events, ["prepare", "stop", "start old"])

    def test_restore_failure_never_claims_rollback(self):
        self.guard.timeout = 0.05
        with patch.object(self.guard, "restore", side_effect=OSError):
            self.guard.install("1.7.0")
        self.assertEqual(self.status(), "recovery_failed")
        self.assertTrue(self.guard.snapshot.exists())
        self.assertNotIn("start old", self.deploy.events)

    def test_status_write_error_does_not_skip_recovery(self):
        publish = self.guard.publish

        def fail_during_recovery(state):
            if state == "rolling_back":
                raise OSError
            publish(state)

        self.guard.timeout = 0.05
        with patch.object(self.guard, "publish", side_effect=fail_during_recovery):
            self.guard.install("1.7.0")
        self.assertEqual(self.status(), "rolled_back")
        self.assertEqual(self.deploy.active, "old")
        with sqlite3.connect(self.database) as db:
            self.assertEqual(db.execute("SELECT page FROM progress").fetchone(), (17,))


if __name__ == "__main__":
    unittest.main()
