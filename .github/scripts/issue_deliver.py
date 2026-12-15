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
request with title.txt, body.md, and images/. With no change, it comments comment.md on
the issue instead. It opens no pull request for a change to PROTECTED.
Environment: GH_TOKEN, BOT (the login of the App), GITHUB_REPOSITORY, and
BLOB_READ_WRITE_TOKEN. PYTHONPATH holds scripts.
"""

import argparse
import json
import os
import re
import subprocess
import tempfile
from collections.abc import Callable
from pathlib import Path

from agent.agent import BLOB_API, IMAGE_SUFFIXES, image_markdown, upload

import gh
from flake_agent import DONE

LABEL = "review/human"
PROTECTED = (".github/workflows/", ".github/agents/")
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


def apply(patch: Path) -> list[str]:
    """Stages patch in the checkout and returns the paths that it changes."""
    if not patch.is_file() or patch.stat().st_size == 0:
        return []
    git("apply", "--index", "--binary", str(patch))
    names = git("diff", "--cached", "--name-only", "--no-renames", "-z")
    return [name for name in names.split("\0") if name]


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
) -> str:
    """Opens the pull request, or comments on the issue, and returns its address."""

    def post(path: str, body: dict[str, object]) -> str:
        with tempfile.NamedTemporaryFile("w", suffix=".json") as f:
            json.dump(body, f)
            f.flush()
            args = ("-X", "POST", "--input", f.name, "--jq", ".html_url")
            return gh.api(f"repos/{repo}/{path}", *args, retry=False).strip()

    def comment(text: str) -> str:
        body = f"{DONE}\n{text}\n\n[Run]({run_url})"
        return post(f"issues/{issue}/comments", {"body": body})

    paths = apply(handoff / "change.patch")
    if not paths:
        return comment(
            read(handoff / "comment.md")
            or "The agent opened no pull request and left no comment."
        )
    protected = [path for path in paths if path.startswith(PROTECTED)]
    if protected:
        names = ", ".join(f"`{path}`" for path in protected)
        return comment(
            "The agent opened no pull request, since its change touches files that an"
            f" agent on an issue must not change: {names}."
        )
    body = pull_body(handoff, issue=issue, run_url=run_url, store=store)
    title = " ".join(read(handoff / "title.txt").split())[:MAX_TITLE]
    title = title or f"[agent] Work on issue #{issue}"
    user = gh.api(f"users/{bot}", "--jq", ".id").strip()
    email = f"{user}+{bot}@users.noreply.github.com"
    identity = ("-c", f"user.name={bot}", "-c", f"user.email={email}")
    git("switch", "--quiet", "-c", branch)
    git(*identity, "commit", "--quiet", "--no-verify", "-m", title)
    # The helper reads the token from the environment, so no argument holds it.
    helper = '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f'
    auth = ("-c", "credential.helper=", "-c", f"credential.helper={helper}")
    git(*auth, "push", "--quiet", "origin", f"HEAD:refs/heads/{branch}")
    cmd = ["gh", "pr", "create", "--repo", repo, "--base", "main", "--head", branch]
    cmd += ["--title", title, "--label", LABEL, "--body-file", "-"]
    done = subprocess.run(
        cmd, input=body, check=True, stdout=subprocess.PIPE, text=True
    )
    return done.stdout.strip()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("handoff", type=Path)
    parser.add_argument("--issue", type=int, required=True)
    parser.add_argument("--run-url", required=True)
    parser.add_argument("--branch", required=True)
    args = parser.parse_args()
    token = os.environ["BLOB_READ_WRITE_TOKEN"]
    url = deliver(
        args.handoff,
        repo=os.environ["GITHUB_REPOSITORY"],
        issue=args.issue,
        branch=args.branch,
        run_url=args.run_url,
        bot=os.environ["BOT"],
        store=lambda paths: upload(paths, prefix="agent", token=token, api=BLOB_API),
    )
    print(url)


if __name__ == "__main__":
    main()
