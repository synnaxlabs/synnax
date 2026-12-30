#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Delivers the work of an agent on a GitHub issue, from the files it left.

    python3 issue_deliver.py <handoff> --issue <n> --run-url <url> --branch <name>

The agent reads text that anyone can write, so it holds no token that can write to
GitHub. This script holds one, runs on a machine that the agent never used, and runs
nothing that the agent wrote. From the checkout that the agent started on, it applies
change.patch, pushes it as one commit to the branch, and opens a review/human pull
request with title.txt, body.md, and images/. The agent writes title.txt last, so with
no title there is no pull request, and the issue gets comment.md instead. It opens no
pull request for a change to a file that runs in CI or steers a later agent. With
--failed, for an agent job that failed with no finished work, it says so once per run,
without DONE: Agent - Requeue can run that job again.

The branch name ends in a hash of the change, so a rerun finds the branch and the pull
request of an attempt that failed halfway.

Environment: GH_TOKEN, BOT (the login of the App), GITHUB_REPOSITORY, and
BLOB_READ_WRITE_TOKEN. PYTHONPATH holds scripts.
"""

import argparse
import hashlib
import json
import os
import re
import subprocess
import tempfile
from collections.abc import Callable
from pathlib import Path
from typing import Any

from agent.agent import BLOB_API, IMAGE_SUFFIXES, image_markdown, upload

import gh
from flake_agent import DONE

LABEL = "review/human"
PROTECTED = (
    ".githooks/",
    ".github/",
    ".gitmodules",
    ".sedosaur/",
    "docs/agents/",
    "infra/agent-cli/",
)
# The lists that a check makes a normal code change keep up to date.
LISTS = re.compile(
    r"\.github/(dead-code-py|exports-go|exports-py|exports-go/[^/]+)\.json"
)
# The files and folders that an agent CLI loads from any folder of a checkout, in lower
# case.
AGENT_CONFIG = {
    ".agents",
    ".claude",
    ".codex",
    ".mcp.json",
    "agents.md",
    "agents.override.md",
    "claude.local.md",
    "claude.md",
}
# The Git modes of a symlink and a submodule, whose path does not show what they hold.
LINK_MODES = {"120000", "160000"}
# GitHub refuses a longer body or title.
MAX_TEXT = 60_000
MAX_TITLE = 200
# Stores images and returns their addresses.
Store = Callable[[list[Path]], list[str]]


def read(path: Path) -> str:
    if not path.is_file():
        return ""
    return path.read_text(errors="replace").strip()[:MAX_TEXT]


def git(*args: str) -> str:
    return subprocess.run(
        ["git", *args], check=True, stdout=subprocess.PIPE, text=True
    ).stdout


def apply(patch: Path) -> dict[str, set[str]]:
    """Stages patch in the checkout and returns each path that it changes, with its Git
    modes before and after. A rename changes both of its paths."""
    if not patch.is_file() or patch.stat().st_size == 0:
        return {}
    git("apply", "--index", "--binary", str(patch))
    raw = git("diff", "--cached", "--raw", "--no-renames", "-z").split("\0")
    # Each change is ":<old mode> <new mode> <old hash> <new hash> <status>", then the
    # path.
    return {
        path: set(change.removeprefix(":").split()[:2])
        for change, path in zip(raw[::2], raw[1::2], strict=False)
    }


def is_protected(path: str, modes: set[str]) -> bool:
    """Tells whether the change of path, with its Git modes, can run in CI or steer a
    later agent."""
    # macOS and Windows find a file by its name in any case.
    folded = path.casefold()
    if modes & LINK_MODES or not AGENT_CONFIG.isdisjoint(folded.split("/")):
        return True
    return folded.startswith(PROTECTED) and not LISTS.fullmatch(path)


def pull_body(handoff: Path, *, issue: int, run_url: str, store: Store) -> str:
    """Returns the body of the pull request, which always names the issue."""
    body = read(handoff / "body.md")
    if not re.search(rf"^(?:Fixes|Refs) #{issue}\s*$", body, re.MULTILINE):
        body = f"Refs #{issue}\n\n{body}"
    images = [
        path
        for path in sorted((handoff / "images").glob("*"))
        if path.suffix.lower() in IMAGE_SUFFIXES
    ]
    pictures = image_markdown(images, store(images)) if images else ""
    run = f"An agent wrote this from issue #{issue}: [run]({run_url})."
    return "\n\n".join(part for part in (body, pictures, run) if part)


def deliver(
    handoff: Path,
    *,
    repo: str,
    issue: int,
    branch: str,
    run_url: str,
    bot: str,
    store: Store,
    failed: bool = False,
) -> str:
    """Opens the pull request, or comments on the issue, and returns its address."""

    def post(path: str, body: dict[str, Any], *, jq: str = ".html_url") -> str:
        with tempfile.NamedTemporaryFile("w", suffix=".json") as f:
            json.dump(body, f)
            f.flush()
            args = ("-X", "POST", "--input", f.name, "--jq", jq)
            return gh.api(f"repos/{repo}/{path}", *args, retry=False).strip()

    def comment(text: str) -> str:
        body = f"{DONE}\n{text}\n\n[Run]({run_url})"
        return post(f"issues/{issue}/comments", {"body": body})

    title = " ".join(read(handoff / "title.txt").split())[:MAX_TITLE]
    patch = handoff / "change.patch"
    changes = apply(patch) if title else {}
    if not changes:
        text = read(handoff / "comment.md")
        if failed and not text:
            path = f"issues/{issue}/comments"
            note = f"The agent job failed before it finished: [run]({run_url})."
            find = f".[] | select(.body == {json.dumps(note)}) | .html_url"
            old = gh.api(
                f"repos/{repo}/{path}?per_page=100", "--paginate", "--jq", find
            )
            return old.partition("\n")[0] or post(path, {"body": note})
        return comment(
            text or "The agent ended with no finished change and no comment."
        )
    protected = [path for path, modes in changes.items() if is_protected(path, modes)]
    if protected:
        names = ", ".join(f"`{path}`" for path in protected)
        return comment(
            "The agent opened no pull request, since its change touches files that an"
            f" agent on an issue must not change: {names}."
        )
    branch = f"{branch}-{hashlib.sha256(patch.read_bytes()).hexdigest()[:8]}"
    # The helper reads the token from the environment, so no argument holds it.
    helper = '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f'
    auth = ("-c", "credential.helper=", "-c", f"credential.helper={helper}")
    if not git(*auth, "ls-remote", "origin", f"refs/heads/{branch}"):
        user = gh.api(f"users/{bot}", "--jq", ".id").strip()
        email = f"{user}+{bot}@users.noreply.github.com"
        identity = ("-c", f"user.name={bot}", "-c", f"user.email={email}")
        git(*identity, "commit", "--quiet", "--no-verify", "-m", title)
        git(*auth, "push", "--quiet", "origin", f"HEAD:refs/heads/{branch}")
    find = f"repos/{repo}/pulls?state=all&head={repo.split('/')[0]}:{branch}"
    found = gh.api(find, "--jq", ".[0] // empty | [.number, .html_url] | @tsv")
    if not found:
        body = pull_body(handoff, issue=issue, run_url=run_url, store=store)
        pull = {"title": title, "body": body, "head": branch, "base": "main"}
        found = post("pulls", pull, jq="[.number, .html_url] | @tsv")
    number, url = found.split()
    post(f"issues/{number}/labels", {"labels": [LABEL]}, jq="length")
    return url


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("handoff", type=Path)
    parser.add_argument("--issue", type=int, required=True)
    parser.add_argument("--run-url", required=True)
    parser.add_argument("--branch", required=True)
    parser.add_argument("--failed", action="store_true")
    args = parser.parse_args()
    token = os.environ["BLOB_READ_WRITE_TOKEN"]
    url = deliver(
        args.handoff,
        repo=os.environ["GITHUB_REPOSITORY"],
        issue=args.issue,
        branch=args.branch,
        run_url=args.run_url,
        bot=os.environ["BOT"],
        failed=args.failed,
        store=lambda paths: upload(paths, prefix="agent", token=token, api=BLOB_API),
    )
    print(url)


if __name__ == "__main__":
    main()
