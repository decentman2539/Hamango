"""Read-only release check, run again under the publish job's concurrency lock."""

import os
import re
import subprocess
from pathlib import Path


def version_key(version):
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", version):
        raise ValueError(f"Expected X.Y.Z, got {version!r}")
    return tuple(map(int, version.split(".")))


def should_publish(version, published):
    candidate = version_key(version)
    return all(candidate > version_key(tag[1:]) for tag in published if tag.startswith("v"))


def release_notes(version, changelog):
    sections = re.split(r"^## +", changelog, flags=re.MULTILINE)[1:]
    notes = [body.strip() for title, _, body in (s.partition("\n") for s in sections)
             if title.strip() == version]
    if len(notes) != 1 or not notes[0]:
        raise ValueError(f"Expected one nonempty '## {version}' section in CHANGELOG.md")
    return notes[0]


def plan():
    version = Path("VERSION").read_text().strip()
    version_key(version)
    publish = False
    if os.environ["GITHUB_EVENT_NAME"] == "push" and os.environ["GITHUB_REF"] == "refs/heads/main":
        repo = "repos/" + os.environ["GITHUB_REPOSITORY"]
        head = subprocess.check_output(
            ["gh", "api", repo + "/git/ref/heads/main", "--jq", ".object.sha"], text=True).strip()
        if head == os.environ["GITHUB_SHA"]:
            published = subprocess.check_output([
                "gh", "api", repo + "/releases", "--paginate", "--jq",
                ".[] | select(.draft == false and .prerelease == false) | .tag_name",
            ], text=True).splitlines()
            publish = should_publish(version, published)
    if publish:
        notes = release_notes(version, Path("CHANGELOG.md").read_text())
        (Path(os.environ["RUNNER_TEMP"]) / "release.md").write_text(notes + "\n")
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        print(f"version={version}", file=out)
        print(f"publish={str(publish).lower()}", file=out)
    print(f"Hamango {version}: {'publish' if publish else 'build only'}")


if __name__ == "__main__":
    plan()
