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
            env={"PATH": f"{self.gh.bin_dir}:/usr/bin:/bin", "GITHUB_TOKEN": "x"},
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
            "git push origin x \\\n  --force-with-lease",
            "bash <<'EOF'\ngit push --force\nEOF",
            "ssh host bash -s <<EOF\ngit push -f\nEOF",
            "jq . <<< '{}'\ngit push -f\nfoo",
            "cat <<'EOF' | bash\ngit push --force\nEOF",
            "ssh host 'bash -s' <<EOF\ngit push -f\nEOF",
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
            "bash script.sh <<'EOF'\ngit push -f\nEOF",
            "cat <<'EOF' | bash -c 'cat'\ngit push -f\nEOF",
            "gh stack push",
            "gh stack sync",
            "gh stack rebase",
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
            "git stash drop",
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
            "pnpm build:vite-plugin",
            "pnpm dlx --package typescript@7 tsc --noEmit",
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
            "pnpm add -D vitest",
            "pnpm why eslint",
            "pnpm -F console update turbo",
            "env \\\n  GOOS=linux go version",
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
            "gh pr edit --add-label b 1; gh pr edit --add-label b 2; "
            "gh pr edit --add-label b 3; gh pr edit --add-label b 4",
            "gh issue edit 1 2 3 4 --add-label x",
            "gh api -X POST repos/o/r/pulls/5/reviews -f event=APPROVE",
            "gh api graphql -f query='mutation { submitPullRequestReview(input: "
            "{event: APPROVE}) }'",
            "gh api -X PUT repos/o/r/pulls/5/reviews/1/dismissals -f message=x",
            "gh api -X PUT repos/o/r/pulls/5/merge",
            "gh api \\\n  -X PUT repos/o/r/branches/main/protection --input p.json",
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
            "gh pr edit 1 --add-label a --add-label b --remove-label c --add-label d",
            "gh api -X POST repos/o/r/pulls/5/reviews -f event=COMMENT -f body=x",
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

    @pytest.mark.parametrize(
        "command",
        [
            'gh api -X PATCH repos/o/r/pulls/5 --input - <<\'EOF\'\n{"body": "x"}\nEOF',
            "gh api -X PATCH repos/o/r/issues/5 -f body=x",
            "gh api -X PATCH repos/{owner}/{repo}/pulls/5 -f body=x",
            "gh api -X PATCH repos/$REPO/pulls/5 -f body=x",
            "R=o/r; gh api -X PATCH repos/$R/pulls/5 -f body=x",
            "jq -n --arg b x '{body: $b}' | "
            "gh api -X PATCH repos/o/r/pulls/5 --input -",
            "gh api -X PATCH repos/o/r/pulls/5 --input missing.json",
            "python3 build.py > p.json && "
            "gh api -X PATCH repos/o/r/pulls/5 --input - < p.json",
            "./make_patch.sh | gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq -c . patch.json | gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq -n --rawfile b body.md '{body: $b}' | "
            "gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq '.body = \"x\"' tmpl.json | "
            "gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq '{body: $b}' --rawfile b body.md pr.json | "
            "gh api -X PATCH repos/o/r/pulls/5 --input -",
            "python3 - <<'EOF' | gh api -X PATCH repos/o/r/pulls/5 --input -\n"
            "import json; print(json.dumps({'body': 'x'}))\nEOF",
            'gh pr edit 5 --body "New" && gh pr view 5 --json body --jq .body',
            "gh pr view 5 --json title,body; gh pr edit 5 --body x",
            'gh pr edit --body "New" 5',
        ],
    )
    def test_should_deny_another_body_replacement(
        self, hook: Hook, command: str
    ) -> None:
        (hook.path / "body.md").write_text("New text")
        (hook.path / "tmpl.json").write_text('{"title": "x"}')
        (hook.path / "pr.json").write_text(json.dumps({"body": BLOCK}))
        assert hook.run(command) == "deny"

    @pytest.mark.parametrize(
        "command",
        [
            "gh api graphql -f query='mutation { updatePullRequest(input: "
            '{pullRequestId: "PR_1", body: "x"}) { pullRequest { id } } }\'',
            "gh api graphql -f query='mutation($id: ID!) { updatePullRequest("
            'input: {pullRequestId: $id, body: "x"}) { clientMutationId } }\' '
            "-f id=PR_1",
            "gh api graphql -f query='mutation($input: UpdatePullRequestInput!) { "
            "updatePullRequest(input: $input) { clientMutationId } }' "
            "-F 'input[pullRequestId]=PR_1' -F 'input[body]=x'",
            "gh api graphql --input - <<'EOF'\n"
            '{"query": "mutation { updatePullRequest(input: {pullRequestId: '
            '\\"PR_1\\", body: \\"x\\"}) { clientMutationId } }"}\nEOF',
            "gh api graphql --input - <<'EOF'\n"
            '{"query": "mutation($i: UpdatePullRequestInput!) { updatePullRequest('
            'input: $i) { clientMutationId } }", "variables": {"i": '
            '{"pullRequestId": "PR_1", "body": "x"}}}\nEOF',
        ],
    )
    def test_should_deny_a_graphql_body_on_a_pr_with_a_block(
        self, hook: Hook, command: str
    ) -> None:
        hook.gh.serve("api graphql", {"data": {"node": {"body": BLOCK}}})
        assert hook.run(command) == "deny"
        assert 'node(id:"PR_1")' in " ".join(hook.gh.calls()[-1])

    def test_should_check_a_mutation_a_script_builds(self, hook: Hook) -> None:
        hook.gh.serve("api graphql", {"data": {"node": {"body": BLOCK}}})
        command = (
            "python3 - <<'EOF' | gh api graphql --input -\n"
            "print('mutation { updatePullRequest(input: {pullRequestId: "
            '\\"PR_1\\", body: \\"x\\"}) { clientMutationId } }\')\nEOF'
        )
        assert hook.run(command) == "deny"

    def test_should_check_the_branch_pr_when_the_id_is_computed(
        self, hook: Hook
    ) -> None:
        command = (
            "gh api graphql -f query='mutation($id: ID!) { updatePullRequest("
            'input: {pullRequestId: $id, body: "x"}) { clientMutationId } }\' '
            '-f id="$(gh pr view 5 --json id -q .id)"'
        )
        assert hook.run(command) == "deny"
        assert hook.gh.calls()[-1][:3] == ["pr", "view", "5"]

    def test_should_check_the_branch_pr_when_no_pr_is_named(self, hook: Hook) -> None:
        command = (
            "gh api graphql -f query='mutation($id: ID!) { updatePullRequest("
            'input: {pullRequestId: $id, body: "x"}) { clientMutationId } }\' '
            '-f id="$ID"'
        )
        assert hook.run(command) == "deny"
        assert hook.gh.calls()[-1][:3] == ["pr", "view", "--json"]

    def test_should_allow_a_graphql_body_on_a_pr_with_no_block(
        self, hook: Hook
    ) -> None:
        hook.gh.serve("api graphql", {"data": {"node": {"body": "Fixes A."}}})
        command = (
            "gh api graphql -f query='mutation { updatePullRequest(input: "
            '{pullRequestId: "PR_1", body: "x"}) { clientMutationId } }\''
        )
        assert hook.run(command) is None

    @pytest.mark.parametrize(
        "command",
        [
            "gh api graphql -f query='mutation { updatePullRequest(input: "
            '{pullRequestId: "PR_1", title: "x"}) { pullRequest { body } } }\'',
            "gh api -X PATCH repos/o/r/pulls/5 --input - <<'EOF'\n"
            '{"state": "closed"}\nEOF',
            "gh api -X PATCH repos/o/r/pulls/5 --input - <<'EOF'\n"
            '{"title": "x"}\nEOF',
            """echo '{"state":"closed"}' | """
            "gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq -n '{state: \"closed\"}' | gh api -X PATCH repos/o/r/pulls/5 --input -",
        ],
    )
    def test_should_allow_a_patch_that_keeps_the_body(
        self, hook: Hook, command: str
    ) -> None:
        hook.gh.serve("api graphql", {"data": {"node": {"body": BLOCK}}})
        assert hook.run(command) is None

    def test_should_look_up_the_named_repository(self, hook: Hook) -> None:
        hook.run("gh pr edit 5 -R other/repo --body x")
        call = hook.gh.calls()[-1]
        assert call[:3] == ["pr", "view", "5"]
        assert call[-2:] == ["--repo", "other/repo"]

    def test_should_allow_the_edit_when_the_body_cannot_be_read(
        self, hook: Hook
    ) -> None:
        hook.gh.fail("pr view", "no network")
        assert hook.run('gh pr edit 5 --body "New text"') is None

    @pytest.mark.parametrize(
        "command",
        [
            "gh pr edit 5 --body-file=b.md",
            "gh pr edit 5 --body-file - < b.md",
            "cat b.md | gh pr edit 5 --body-file -",
            "cd sub && gh pr edit 5 --body-file c.md",
        ],
    )
    def test_should_see_the_block_in_every_file_form(
        self, hook: Hook, command: str
    ) -> None:
        (hook.path / "b.md").write_text(f"New\n\n{BLOCK}")
        (hook.path / "sub").mkdir()
        (hook.path / "sub" / "c.md").write_text(f"New\n\n{BLOCK}")
        assert hook.run(command) is None

    @pytest.mark.parametrize(
        "command",
        [
            "jq . pr.json | gh api -X PATCH repos/o/r/pulls/5 --input -",
            "jq -c --indent 2 . pr.json | gh api -X PATCH repos/o/r/pulls/5 --input -",
        ],
    )
    def test_should_read_the_file_a_jq_identity_filter_sends(
        self, hook: Hook, command: str
    ) -> None:
        (hook.path / "pr.json").write_text(json.dumps({"body": f"New\n\n{BLOCK}"}))
        assert hook.run(command) is None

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
            "env | grep GITHUB",
            "env | grep -v PATH",
            "cat .env | head",
            "cat ~/.aws/credentials | grep -v '^#'",
            "gh auth token | tee /dev/stderr",
            "gh auth token | cat",
            "echo $GH_TOKEN | tee x",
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
            "env | cut -d= -f1",
            "env | grep -c GITHUB",
            "env | sed 's/=.*//'",
            "env | grep -i '^UV_\\|PYTHON' | sed 's/=.*/=x/'",
            "cd x; cat > shapes.py <<'EOF'\nprint(env)\nEOF",
            "security find-generic-password -s x -w | jq -r .app_id",
            "cut -d= -f1 .env",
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
