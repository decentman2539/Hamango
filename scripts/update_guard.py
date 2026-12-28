"""Host-side Hamango update supervisor. Only the job socket and status are shared."""
import argparse
from contextlib import closing, suppress
import fcntl
import http.client
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import sqlite3
import subprocess
import tempfile
import time
from urllib.parse import urlsplit

from release import version_key


def run(*cmd, timeout=120):
    return subprocess.run(cmd, check=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                          text=True, timeout=timeout).stdout.strip()


def record(event, start, **fields):
    # An unavailable log sink must never trigger or interrupt a rollback.
    with suppress(OSError):
        print(json.dumps(dict(event=event, duration_ms=round((time.monotonic()-start)*1000), **fields)), flush=True)


def atomic(path, text, mode=0o640):
    tmp = tempfile.NamedTemporaryFile(dir=path.parent, delete=False)
    try:
        with tmp:
            tmp.write(text.encode())
            tmp.flush()
            os.fchmod(tmp.fileno(), mode)
            os.fsync(tmp.fileno())
        os.replace(tmp.name, path)
    finally:
        Path(tmp.name).unlink(missing_ok=True)


def check_db(path):
    with closing(sqlite3.connect(path.as_uri()+"?mode=ro", uri=True)) as db:
        if db.execute("PRAGMA quick_check").fetchone() != ("ok",):
            raise RuntimeError("invalid database")


class Guard:
    timeout = 120
    interval = 1

    def __init__(self, control, database, url, deployment):
        self.control, self.database, self.deploy = control, database, deployment
        self.control.mkdir(exist_ok=True, mode=0o750)
        self.snapshot = control.parent / "before-update.sqlite"
        self.marker = database.with_name(database.name + ".update-probe")
        self.url = urlsplit(url)
        if self.url.scheme != "http" or self.url.hostname not in ("127.0.0.1", "::1") or not self.url.port:
            raise ValueError("Use the local service port")
        self.target, self.job = "", ""
        self.started = time.monotonic()

    def publish(self, state):
        info = dict(state=state, mode=self.deploy.mode, target=self.target, job=self.job)
        atomic(self.control / "status.json", json.dumps(info))
        record("update.guard", self.started, **info)

    def probe(self):
        # Both files must be visible to the same process, including inside Docker.
        with closing(http.client.HTTPConnection(self.url.hostname, self.url.port, timeout=3)) as conn:
            conn.request("GET", "/healthz", headers={"X-Hamango-Probe": "1"})
            health = conn.getresponse()
            health.read()
            if health.status != 200 or health.getheader("X-Hamango-Job") != self.job:
                raise RuntimeError("unexpected database, service or update directory")
            conn.request("GET", "/version")
            result = conn.getresponse()
            if result.status != 200:
                raise RuntimeError("version unavailable")
            return json.load(result)["version"]

    def verify(self, version):
        deadline = time.monotonic()+self.timeout
        healthy = 0
        while True:
            try:
                healthy = healthy + 1 if self.probe() == version else 0
                if healthy >= 3:
                    return
            except (OSError, http.client.HTTPException, RuntimeError, ValueError, KeyError):
                healthy = 0
            if time.monotonic() >= deadline:
                raise TimeoutError("startup")
            time.sleep(self.interval)

    def stop(self):
        self.deploy.stop()
        # A mismatched unit or Compose project must never result in replacing a live DB.
        try:
            with socket.create_connection((self.url.hostname, self.url.port), timeout=2):
                raise RuntimeError("service still listening")
        except ConnectionRefusedError:
            pass

    def backup(self):
        # The service is already stopped. SQLite's backup API includes committed WAL pages.
        with tempfile.TemporaryDirectory(dir=self.snapshot.parent) as tmp:
            dest = Path(tmp) / "snapshot"
            with closing(sqlite3.connect(self.database.as_uri()+"?mode=ro", uri=True)) as src, \
                 closing(sqlite3.connect(dest)) as dst:
                src.backup(dst)
                dst.execute("PRAGMA journal_mode=DELETE")
            check_db(dest)
            os.chmod(dest, 0o600)
            os.replace(dest, self.snapshot)

    def restore(self):
        check_db(self.snapshot)
        with tempfile.TemporaryDirectory(dir=self.database.parent) as tmp:
            dest = Path(tmp) / "restored"
            shutil.copyfile(self.snapshot, dest)
            os.chmod(dest, 0o600)
            os.chown(dest, self.owner.st_uid, self.owner.st_gid)
            with dest.open("rb") as f:
                os.fsync(f.fileno())
            for suffix in ("-wal", "-shm", "-journal"):
                Path(str(self.database)+suffix).unlink(missing_ok=True)
            os.replace(dest, self.database)

    def install(self, target, accepted=lambda: None):
        self.target, self.job = target, secrets.token_hex(12)
        self.started = time.monotonic()
        self.publish("running")
        accepted()
        stopped = switched = False
        stage = "preflight"
        try:
            self.owner = self.database.stat()
            atomic(self.marker, self.job, 0o644)
            previous = self.probe()
            if version_key(target) <= version_key(previous):
                raise ValueError("not an upgrade")
            stage = "prepare"
            old, new = self.deploy.prepare(target)
            if self.probe() != previous:
                raise RuntimeError("deployment changed")
            stage = "stop"
            stopped = True
            self.stop()
            stage = "snapshot"
            self.backup()
            stage = "switch"
            self.publish("verifying")
            switched = True
            self.deploy.start(new)
            stage = "health"
            self.verify(target)
            self.publish("succeeded")
        except Exception as exc:
            record("update.failure", self.started, stage=stage, job=self.job, reason=type(exc).__name__,
                   code=getattr(exc, "returncode", None))
            if not stopped:
                self.publish("failed")
                return
            try:
                self.publish("rolling_back")
            except OSError as err:
                # After a switch the previous state (verifying) already blocks writes.
                record("update.status_error", self.started, job=self.job, reason=type(err).__name__)
            try:
                if switched:
                    self.stop()
                    self.restore()
                self.deploy.start(old)
                self.verify(previous)
                self.publish("rolled_back" if switched else "failed")
            except Exception as recovery:
                record("update.recovery", self.started, job=self.job, reason=type(recovery).__name__)
                self.publish("recovery_failed")
        finally:
            self.marker.unlink(missing_ok=True)


class Source:
    mode = "source"

    def __init__(self, root, unit):
        self.root, self.unit = root, unit
        self.current = root / "current"

    def prepare(self, version):
        version_key(version)
        old = self.current.resolve(strict=True)
        if not self.current.is_symlink() or old.parent != self.root:
            raise ValueError("invalid current directory")
        pid = int(run("systemctl", "--user", "show", self.unit, "-p", "MainPID", "--value"))
        if not old.samefile(f"/proc/{pid}/cwd"):
            raise RuntimeError("wrong unit")
        with tempfile.TemporaryDirectory(dir=self.root) as tmp:
            src = Path(tmp)
            run("git", "init", "-q", src)
            run("git", "-C", src, "fetch", "--depth=1", "--no-tags",
                "https://github.com/decentman2539/Hamango.git", "refs/tags/v"+version)
            run("git", "-C", src, "checkout", "-q", "--detach", "FETCH_HEAD")
            if (src / "VERSION").read_text().strip() != version:
                raise ValueError("version mismatch")
            for cmd in (["npm", "--prefix", "web", "ci", "--no-audit", "--no-fund"],
                        ["npm", "--prefix", "web", "run", "build"], ["sh", "scripts/build-local.sh"]):
                subprocess.run(cmd, cwd=src, check=True, timeout=420, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL)
            if not os.access(src / ".local/hamango", os.X_OK) or not (src / "web/dist/index.html").stat().st_size:
                raise RuntimeError("missing artifacts")
            new = Path(tempfile.mkdtemp(prefix="release-"+version+".", dir=self.root))
            for name in (".local/hamango", "web/dist"):
                (new / name).parent.mkdir()
                (src / name).rename(new / name)
        if not self.current.samefile(old):
            raise RuntimeError("release changed")
        return old, new

    def stop(self):
        run("systemctl", "--user", "stop", self.unit)

    def start(self, release):
        with tempfile.TemporaryDirectory(dir=self.root) as tmp:
            link = Path(tmp) / "next"
            link.symlink_to(release)
            os.replace(link, self.current)
        try:
            run("systemctl", "--user", "reset-failed", self.unit)
        except subprocess.CalledProcessError:
            pass  # A cleanly stopped unit may already have been unloaded.
        run("systemctl", "--user", "start", self.unit)


class Compose:
    mode = "compose"

    def __init__(self, compose):
        self.command = ["docker", "compose", "-f", compose]
        self.override = compose.with_name("hamango-image.json")

    def prepare(self, version):
        version_key(version)
        container = run(*self.command, "ps", "-q", "hamango")
        digest = run("docker", "inspect", "-f", "{{.Image}}", container)
        old = "hamango-previous:" + digest.removeprefix("sha256:")
        run("docker", "image", "tag", digest, old)
        new = "decentman123/hamango:" + version
        run("docker", "pull", new, timeout=600)
        label = '{{index .Config.Labels "org.opencontainers.image.version"}}'
        if run("docker", "image", "inspect", "-f", label, new) != version:
            raise RuntimeError("version mismatch")
        return old, new

    def stop(self):
        run(*self.command, "stop", "hamango")

    def start(self, release):
        atomic(self.override, json.dumps({"services": {"hamango": {"image": release}}}))
        run(*self.command, "-f", self.override, "up", "-d", "--no-deps", "--force-recreate",
            "--no-build", "--pull", "never", "hamango")


def serve(guard):
    with (guard.control / "lock").open("a") as lock, socket.socket(socket.AF_UNIX) as listener:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        status = guard.control / "status.json"
        if status.exists():
            last = json.loads(status.read_text())
            # Do not silently unlock a database if the host itself stopped mid-switch.
            if last["state"] in ("verifying", "rolling_back", "recovery_failed"):
                raise SystemExit("Incomplete recovery: check service and snapshot before removing status.json")
            if last["state"] == "running":
                guard.publish("failed")
            elif last["mode"] != guard.deploy.mode:
                guard.publish("idle")
        else:
            guard.publish("idle")
        path = guard.control / "guard.sock"
        path.unlink(missing_ok=True)
        listener.bind(str(path))
        os.chmod(path, 0o660)
        listener.listen(1)
        while True:
            conn, _ = listener.accept()
            with conn:
                conn.settimeout(2)
                try:
                    with conn.makefile("rb") as f:
                        target = f.readline(64).decode("ascii").strip()
                    version_key(target)
                except (OSError, ValueError):
                    continue

                def accepted():
                    try:
                        conn.sendall(b"ok\n")
                    except OSError:
                        pass

                guard.install(target, accepted)
                if json.loads(status.read_text())["state"] == "recovery_failed":
                    raise SystemExit("Recovery failed; check service and snapshot")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--storage", required=True, type=Path)
    parser.add_argument("--database", required=True, type=Path)
    parser.add_argument("--url", required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--source", type=Path)
    mode.add_argument("--compose", type=Path)
    parser.add_argument("--unit", default="hamango.service")
    args = parser.parse_args()
    os.umask(0o027)
    os.environ["GIT_TERMINAL_PROMPT"] = "0"
    deploy = Source(args.source.resolve(), args.unit) if args.source else Compose(args.compose.resolve())
    args.storage.mkdir(mode=0o750, parents=True, exist_ok=True)
    serve(Guard(args.storage.resolve() / "control", args.database.resolve(strict=True), args.url, deploy))


if __name__ == "__main__":
    started = time.monotonic()
    try:
        main()
    except Exception as exc:
        record("update.stopped", started, reason=type(exc).__name__)
        raise SystemExit(1) from None
