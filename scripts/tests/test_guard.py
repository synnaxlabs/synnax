#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import sys
from pathlib import Path

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[2] / ".claude" / "hooks" / "guard.py"
BLOCK = "<!-- sedosaur_comment -->\nScore 5/5\n<!-- /sedosaur_comment -->"


class Hook:
    """Runs the hook as Claude Code does, with a fake `gh` and no slot wrappers."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self.gh = FakeGH(path)
        self.gh.serve("pr view", {"body": f"Fixes A.\n\n{BLOCK}"})

    def slots(self, *names: str) -> None:
        for name in names:
            wrapper = self.gh.bin_dir / name
            wrapper.write_text('#!/bin/sh\nexec "$@"\n')
            wrapper.chmod(0o755)

    def run(self, command: str, tool: str = "Bash") -> str | None:
        """Returns the decision for a command, or None when the hook lets it run."""
        event = {
            "hook_event_name": "PreToolUse",
            "tool_name": tool,
            "tool_input": {"command": command},
            "cwd": str(self.path),
        }
        out = subprocess.run(
            [sys.executable, str(SCRIPT)],
            input=json.dumps(event),
            capture_output=True,
            text=True,
            env={"PATH": f"{self.gh.bin_dir}:/usr/bin:/bin"},
            check=True,
        ).stdout
        if not out:
            return None
        result = json.loads(out)["hookSpecificOutput"]
        assert result["permissionDecisionReason"]
        decision: str = result["permissionDecision"]
        return decision


@pytest.fixture
def hook(tmp_path: Path) -> Hook:
    return Hook(tmp_path)


class TestForcePush:
    @pytest.mark.parametrize(
        "command",
        [
            "git push --force",
            "git push -f origin main",
            "git push -uf origin x",
            "git push --force-with-lease origin x",
            "git push --force-with-lease=x:abc origin x",
            "git push --force-if-includes origin x",
            "git push origin +x",
            "git push origin +HEAD:refs/heads/x",
            "git -C /repo push --force",
            "make && git push -f",
            "echo $(git push -f)",
            "bash -c 'git push --force'",
            "for b in a b; do git push -f origin $b; done",
        ],
    )
    def test_should_deny_a_force_push(self, hook: Hook, command: str) -> None:
        assert hook.run(command) == "deny"

    def test_should_check_a_monitor_command(self, hook: Hook) -> None:
        assert hook.run("git push -f", tool="Monitor") == "deny"

    @pytest.mark.parametrize(
        "command",
        [
            "git push",
            "git push -u origin x",
            "git push origin x --follow-tags",
            "git commit --amend --no-edit",
            "git rebase origin/main",
            'git commit -m "never use git push --force"',
            "grep -- --force file",
        ],
    )
    def test_should_allow_a_plain_push(self, hook: Hook, command: str) -> None:
        assert hook.run(command) is None


class TestStash:
    @pytest.mark.parametrize(
        "command",
        [
            "git stash",
            "git stash pop",
            "git stash push",
            "git stash -u",
            "git stash save wip",
            "git stash clear",
            "git stash apply",
            "git stash apply stash@{0}",
        ],
    )
    def test_should_deny_a_shared_stack_change(self, hook: Hook, command: str) -> None:
        assert hook.run(command) == "deny"

    @pytest.mark.parametrize(
        "command",
        [
            "git stash push -u -m agent-x",
            "git stash -u -m agent-x",
            "git stash push --message=agent-x",
            "git stash list --format='%H %gs'",
            "git stash apply 3f2a9c1",
            "git stash drop stash@{2}",
            "git stash show -p",
            "git stash apply -q $SHA",
            "git stash apply -q $(git stash list --format='%H %gs' | grep x)",
        ],
    )
    def test_should_allow_the_tagged_flow(self, hook: Hook, command: str) -> None:
        assert hook.run(command) is None


class TestSlots:
    @pytest.mark.parametrize(
        "command",
        [
            "go test ./...",
            "cd core && go build ./...",
            "GOFLAGS=-race go test ./x",
            "ginkgo -r",
            "golangci-lint run ./...",
            "pnpm test",
            "pnpm -F console check-types",
            "pnpm exec vitest run x.spec.ts",
            "vitest run",
            "eslint src",
            "tsc --noEmit",
            "bazel build //driver/...",
            "bazel test //x:y",
        ],
    )
    def test_should_deny_a_build_without_its_slot(
        self, hook: Hook, command: str
    ) -> None:
        hook.slots("go-slot", "node-slot", "bazel-slot")
        assert hook.run(command) == "deny"

    @pytest.mark.parametrize(
        "command",
        [
            "go-slot go test ./...",
            "cd core && go-slot go build ./...",
            "node-slot pnpm test",
            "bazel-slot bazel build //driver/...",
            "go-slot bash -c 'go test ./x && go vet ./x'",
            "go version",
            "go mod tidy",
            "pnpm install",
            "tsc --version",
            "bazel info",
            "golangci-lint fmt ./x.go",
        ],
    )
    def test_should_allow_a_wrapped_or_light_command(
        self, hook: Hook, command: str
    ) -> None:
        hook.slots("go-slot", "node-slot", "bazel-slot")
        assert hook.run(command) is None

    def test_should_allow_any_build_without_the_wrappers(self, hook: Hook) -> None:
        assert hook.run("go test ./... && pnpm test && bazel build //x") is None


class TestMaintainerActions:
    @pytest.mark.parametrize(
        "command",
        [
            "gh pr review 5 --approve",
            "gh pr merge 5 --admin --squash",
            'gh pr comment 5 --body "@sedosaur dismiss not a bug"',
            "gh api -X POST repos/o/r/actions/runs/1/pending_deployments -f s=a",
            "gh api -X PUT repos/o/r/branches/main/protection --input p.json",
            "gh api repos/o/r/rulesets/3 -X PATCH -f enforcement=disabled",
            "gh api graphql -f query='mutation { dequeuePullRequest(input: {}) }'",
            "gh api graphql -f query='mutation { enqueuePullRequest(jump: true) }'",
            "gh pr edit 1 --add-label x; gh pr edit 2 --add-label x; "
            "gh pr edit 3 --add-label x; gh pr edit 4 --add-label x",
            "for n in 1 2; do gh pr edit $n --add-label review/bot; done",
        ],
    )
    def test_should_ask(self, hook: Hook, command: str) -> None:
        assert hook.run(command) == "ask"

    def test_should_read_a_comment_body_file(self, hook: Hook) -> None:
        (hook.path / "c.md").write_text("@sedosaur dismiss\n\nIt is fine.")
        assert hook.run("gh pr comment 5 --body-file c.md") == "ask"

    @pytest.mark.parametrize(
        "command",
        [
            "gh pr review 5 --comment -b ok",
            "gh pr merge 5 --auto --squash",
            "gh api repos/o/r/actions/runs/1/pending_deployments",
            "gh api repos/o/r/rulesets",
            "gh api graphql -f query='{ repository { mergeQueue { entries } } }'",
            "gh pr edit 1 --add-label x && gh pr edit 2 --add-label x",
            "gh pr comment 5 --body '@sedosaur explain'",
        ],
    )
    def test_should_allow_an_agent_action(self, hook: Hook, command: str) -> None:
        assert hook.run(command) is None


class TestBodyEdit:
    def test_should_deny_a_body_without_the_block(self, hook: Hook) -> None:
        assert hook.run('gh pr edit 5 --body "New text"') == "deny"

    def test_should_deny_a_body_file_without_the_block(self, hook: Hook) -> None:
        (hook.path / "b.md").write_text("New text")
        assert hook.run("gh pr edit 5 --body-file b.md") == "deny"

    def test_should_deny_a_rest_body_patch(self, hook: Hook) -> None:
        assert hook.run("gh api -X PATCH repos/o/r/pulls/5 -f body=x") == "deny"

    def test_should_allow_a_body_file_with_the_block(self, hook: Hook) -> None:
        (hook.path / "b.md").write_text(f"New text\n\n{BLOCK}")
        assert hook.run("gh pr edit 5 --body-file b.md") is None

    def test_should_read_a_body_file_through_a_variable(self, hook: Hook) -> None:
        (hook.path / "b.md").write_text(f"New text\n\n{BLOCK}")
        assert hook.run(f"S={hook.path}; gh pr edit 5 --body-file $S/b.md") is None

    def test_should_allow_a_body_fetched_in_the_same_line(self, hook: Hook) -> None:
        command = (
            "gh pr view 5 --json body --jq .body > b.md && "
            "python3 edit.py b.md && gh pr edit 5 --body-file b.md"
        )
        assert hook.run(command) is None

    def test_should_allow_a_heredoc_with_the_block(self, hook: Hook) -> None:
        command = f"gh pr edit 5 --body-file - <<'EOF'\nNew\n{BLOCK}\nEOF"
        assert hook.run(command) is None

    def test_should_allow_a_filtered_fresh_body(self, hook: Hook) -> None:
        command = (
            "gh pr view 5 --json body --jq .body | sed 's/a/b/' | "
            "gh pr edit 5 --body-file -"
        )
        assert hook.run(command) is None

    def test_should_allow_any_body_on_a_pr_with_no_block(self, hook: Hook) -> None:
        hook.gh.serve("pr view", {"body": "Fixes A."})
        assert hook.run('gh pr edit 5 --body "New text"') is None

    def test_should_allow_a_title_edit(self, hook: Hook) -> None:
        assert hook.run('gh pr edit 5 --title "New"') is None


class TestSecrets:
    @pytest.mark.parametrize(
        "command",
        [
            "env",
            "printenv",
            "env | sort",
            "printenv | grep -i token",
            "export",
            "printenv GITHUB_TOKEN",
            'echo "$GITHUB_TOKEN"',
            "cat .env",
            "cat console/.env.local",
            "head -5 ~/.aws/credentials",
            "less server.key",
            "cat ~/.ssh/id_ed25519",
            "cat ~/.config/gh/hosts.yml",
            "gh auth token",
            "gh auth status --show-token",
            "gh secret set NPM_TOKEN --body abc123",
            "security find-generic-password -s x -w",
        ],
    )
    def test_should_deny_a_printed_secret(self, hook: Hook, command: str) -> None:
        assert hook.run(command) == "deny"

    @pytest.mark.parametrize(
        "command",
        [
            "env | grep PATH",
            "env | cut -d= -f1",
            "env GOOS=linux go version",
            "printenv HOME",
            "export FOO=1",
            "set -euo pipefail",
            'echo "${#GITHUB_TOKEN}"',
            "cat .env.example",
            "grep -q API_KEY .env",
            "cat ~/.ssh/id_ed25519.pub",
            "cat driver/http/testutil/test_key.pem",
            "cat cert.pem",
            "gh auth token | docker login ghcr.io --password-stdin",
            'GH_TOKEN="$(gh auth token)" ./x.sh',
            "pbpaste | gh secret set NPM_TOKEN",
            "gh secret list",
            "security find-generic-password -s x -w | gh secret set X",
            "gh auth status",
            "v=$(security find-generic-password -s x -w 2>/dev/null) || exit 1",
            "security add-generic-password -U -a x -s y -w value",
            'sed -n 1,9p x.h | grep "\\.key"',
        ],
    )
    def test_should_allow_a_safe_use(self, hook: Hook, command: str) -> None:
        assert hook.run(command) is None


class TestRobustness:
    @pytest.mark.parametrize(
        "command",
        [
            "",
            "echo 'unbalanced",
            "cat <<EOF\ngit push --force\nEOF",
            "ls # git push -f",
            "echo a#b && ls",
        ],
    )
    def test_should_allow_text_that_is_not_a_command(
        self, hook: Hook, command: str
    ) -> None:
        assert hook.run(command) is None

    def test_should_see_past_a_comment_mid_word(self, hook: Hook) -> None:
        assert hook.run("echo a#b && git push -f") == "deny"

    def test_should_allow_bad_input(self, hook: Hook) -> None:
        out = subprocess.run(
            [sys.executable, str(SCRIPT)], input=b"not json", capture_output=True
        )
        assert out.returncode == 0
        assert out.stdout == b""
