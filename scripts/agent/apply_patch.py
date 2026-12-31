#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Pushes the workflow changes that an agent run held back, as the person who runs it.

Usage: python3 scripts/agent/apply_patch.py RUN_ID [CHECK_RUN_ID] [--repo OWNER/NAME]
    [--yes]

Run it from a checkout of the repository. It downloads the artifact
`agent-change-CHECK_RUN_ID` of the run, or without CHECK_RUN_ID the one
`agent-change-*` artifact, and fails when the run has several. It decrypts the patch
with the GPG private key in the keyring of GNUPGHOME and shows the change. After a yes,
it commits the change in a temporary worktree and pushes it with the `gh` login, never
with force. When the run pushed a branch, it applies only the held files on top of that
branch. Otherwise it applies the whole change on a new branch, `agent/held-RUN_ID`, from
the commit the agent started from. The `gh` login needs the `workflow` scope, since
GitHub refuses a push that changes a workflow without it.
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
from collections.abc import Callable, Sequence
from pathlib import Path

REPO = "synnaxlabs/synnax"
# A credential helper that gives Git the token of the `gh` login.
GH_CREDENTIALS = [
    "-c",
    "credential.helper=",
    "-c",
    "credential.helper=!gh auth git-credential",
]


def run(cmd: Sequence[str], *, cwd: Path | None = None) -> str:
    done = subprocess.run(cmd, cwd=cwd, check=True, stdout=subprocess.PIPE)
    return done.stdout.decode(errors="replace").strip()


def scopes() -> set[str]:
    """Returns the OAuth scopes of the `gh` login. Exits when GitHub names none, as for
    a fine-grained token."""
    head = run(["gh", "api", "--include", "user"]).split("\n\n", 1)[0]
    for line in head.splitlines():
        name, _, value = line.partition(":")
        if name.strip().lower() == "x-oauth-scopes":
            return {s.strip() for s in value.split(",") if s.strip()}
    sys.exit(
        "GitHub names no scopes for the gh login, so the workflow scope cannot be"
        " checked. Log in with: gh auth login --scopes workflow"
    )


def download(run_id: str, check_run_id: str | None, *, repo: str, into: Path) -> Path:
    """Downloads the change artifact of the run and returns its directory."""
    cmd = ["gh", "run", "download", run_id, "--repo", repo, "--dir", str(into)]
    if check_run_id is not None:
        # gh extracts one artifact named by --name into the directory itself.
        run([*cmd, "--name", f"agent-change-{check_run_id}"])
        return into
    run([*cmd, "--pattern", "agent-change-*"])
    found = sorted(p.parent for p in into.glob("*/change.json"))
    if len(found) != 1:
        names = ", ".join(p.name for p in found)
        sys.exit(
            f"Run {run_id} has {len(found)} change artifacts ({names}), not 1. Name"
            " one by the number after agent-change-, as the second argument."
        )
    return found[0]


def main(argv: Sequence[str], *, ask: Callable[[str], str] = input) -> int:
    p = argparse.ArgumentParser(prog="scripts/agent/apply_patch.py")
    p.add_argument("run_id")
    p.add_argument("check_run_id", nargs="?")
    p.add_argument("--repo", default=os.environ.get("GH_REPO", REPO))
    p.add_argument("--yes", action="store_true", help="push without asking")
    a = p.parse_args(argv)
    if "workflow" not in scopes():
        sys.exit(
            "The gh login lacks the workflow scope, so GitHub would refuse the push."
            " Add it with: gh auth refresh --scopes workflow"
        )
    with tempfile.TemporaryDirectory(prefix="agent-change-") as tmp:
        root = Path(tmp)
        into = root / "artifact"
        artifact = download(a.run_id, a.check_run_id, repo=a.repo, into=into)
        info = json.loads((artifact / "change.json").read_text())
        armor = (artifact / "change.patch.asc").read_bytes()
        patch = root / "change.patch"
        patch.write_bytes(
            subprocess.run(
                ["gpg", "--batch", "--quiet", "--decrypt"],
                input=armor,
                check=True,
                stdout=subprocess.PIPE,
            ).stdout
        )
        held: list[str] = info["held"]
        branch: str = info["branch"]
        pushed = bool(branch and run(["git", "ls-remote", "--heads", "origin", branch]))
        if pushed:
            target, base = branch, branch
            include = [f"--include={path}" for path in held]
        else:
            target, base = f"agent/held-{a.run_id}", info["start"]
            include = []
        run(["git", "fetch", "--quiet", "origin", base])
        tree = root / "worktree"
        run(["git", "worktree", "add", "--quiet", "--detach", str(tree), "FETCH_HEAD"])
        try:
            run(["git", "apply", "--index", *include, str(patch)], cwd=tree)
            print(run(["git", "diff", "--cached", "--stat"], cwd=tree))
            print(run(["git", "diff", "--cached"], cwd=tree))
            prompt = f"Push this change to {target} as yourself? [y/N] "
            if not a.yes and ask(prompt).strip().lower() not in ("y", "yes"):
                print("Pushed nothing.")
                return 1
            message = f"Apply the workflow change that agent run {a.run_id} held back"
            run(["git", "commit", "--quiet", "-m", message], cwd=tree)
            push = ["git", *GH_CREDENTIALS, "push", "--quiet", "origin"]
            run([*push, f"HEAD:refs/heads/{target}"], cwd=tree)
        finally:
            run(["git", "worktree", "remove", "--force", str(tree)])
    print(f"Pushed to {target}.")
    if not pushed:
        print(f"Open a PR with: gh pr create --repo {a.repo} --head {target}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
