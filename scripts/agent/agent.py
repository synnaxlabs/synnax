#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs Claude Code or Codex headless on this repository and delivers the result.

Usage: scripts/agent/run (--prompt TEXT | --prompt-file PATH) [--agent claude|codex]
    [--model MODEL] [--max-turns N] [--timeout-minutes N]
    [--output pr|comment|report] [--pr NUMBER] [--title TITLE] [--labels a,b]
    [--image PATH]... [--draft] [--dry-run] [--bin PATH] [--recipient KEY]
    [--sandbox] [--add-dir DIR]... [--app CLIENT_ID --app-key-fd FD]
    [--resume-minutes N] [--transcript PATH --transcript-key KEY]
    [--patch DIR --patch-key KEY]

Outputs:
    pr       Commit the agent's work and open a PR from `agent/<agent>/<slug>`. With
             --pr, behave as comment. When the agent names an open PR with the same
             change in `duplicate.txt` in AGENT_OUT_DIR, push and open nothing. A PR
             that changes a file under CI_PATHS gets review/human in place of any
             other review tier.
    comment  Push the agent's commits to the branch of --pr, then post its final
             message as a comment there.
    report   Write the report to stdout, the step summary, and the `report` step
             output. The report is `report.md` in AGENT_OUT_DIR when the agent
             writes one, else its final message. A run that fails or times out still
             writes the report file. The agent may push and open PRs itself, as the
             App.

--recipient, with report, keeps the report private on a public repository: it writes
only the report encrypted to the GPG public key file KEY, as the `report` step output.
The agent gets no GitHub token, and its stderr, CLI state, and output files are
discarded. The log and the step summary show at most how Claude Code ended: counts and
tool names that quote none of its text. It uses the agent's login in place.

--sandbox runs the shell commands of Claude Code in its sandbox, which needs bubblewrap
and socat. They get no network, no privilege change, and none of SECRETS. Outside the
working directory, the agent's output directory, and each --add-dir directory, they read
no home directory, and Claude's file tools read nothing. They write only to those
directories and a temporary directory. The tools that write files or reach the network
outside the sandbox are off: Edit, Write, NotebookEdit, WebFetch, and WebSearch.

--resume-minutes, for Claude Code, resumes a session that ends with more than N of its
--timeout-minutes left, at most MAX_RESUMES times, and tells it the minutes left. An
agent that ends its turn early then goes on with its task.

--transcript writes the CLI output of each run of the session, encrypted to the GPG
public key file KEY, to PATH. For Claude Code, that is the stream of every message and
tool result. The file is written even when the run fails or times out. A key that
cannot encrypt fails the wrapper before the agent starts. It takes no --recipient, whose
agent keeps nothing but its report.

The last stdout line is the PR URL for pr and comment, and is also written as `pr-url`
to $GITHUB_OUTPUT when it is set. --dry-run runs the agent but pushes, comments, and
opens nothing.

When Claude Code stops at the usage limit of its login, the wrapper writes the reset
time, in Unix seconds, as the `limited-until` step output and exits with LIMITED. When
Claude rejects the token of its login, the wrapper writes the time the agent started, in
Unix seconds, as the `login-broken` step output and exits with REJECTED.

--app names the GitHub App that `gh` and Git act as, and --app-key-fd the open file
descriptor to read its private key from. The wrapper mints an installation token at
start and every 45 minutes while the agent runs, so a run can outlast the hour a token
lives. --recipient takes no --app. Without --app, `gh` and Git use GH_TOKEN or their own
logins.

No agent pushes a change under HELD_PATHS, since GitHub runs a pushed workflow at once
with the secrets of the repository. For pr and comment, the wrapper squashes the
agent's commits into one without those files, pushes it if anything is left, and tells
the person in a PR comment, the step summary, and the `held` step output how to apply
the rest with scripts/agent/apply_patch.py. --patch writes the whole change to
DIR/change.patch.asc, encrypted to the GPG public key file of --patch-key, and the
branch, PR, and held files to DIR/change.json, before any push.

Environment: AGENT_DEFAULT picks the agent when --agent is absent. AGENT_MODEL picks
the Claude Code model when --model is absent, else CLAUDE_MODEL. Codex uses its login's
default model. AGENT_GIT_NAME and AGENT_GIT_EMAIL are the bot identity for commits.
BLOB_READ_WRITE_TOKEN stores screenshots in Vercel Blob, at VERCEL_BLOB_API_URL when
set. A Claude Code or Codex login authenticates the CLI. pr and comment need a clean
checkout. AGENT_DEADLINE, the Unix time the job stops the agent, gives the minutes a
Claude Code run left. CHECK_RUN_ID, the ID of the job's check run, names the artifact
`agent-change-CHECK_RUN_ID` that holds the change.
"""

import argparse
import base64
import hashlib
import http.client
import json
import mimetypes
import os
import re
import secrets
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from collections import Counter
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

AGENTS = ("claude", "codex")
OUTPUTS = ("pr", "comment", "report")
# Without a model, Claude Code uses its login's default, which differs by seat.
CLAUDE_MODEL = "claude-opus-5-5"
BASE = "main"
BLOB_API = "https://vercel.com/api/blob"
BLOB_API_VERSION = "13"
IMAGE_SUFFIXES = {".png", ".jpg", ".jpeg", ".gif", ".webp"}
TEMPLATE = Path(".github/pull_request_template.md")
LINEAR_URL = "https://linear.app/synnax/issue/"
LIMITED = 75
REJECTED = 77
GITHUB_API = "https://api.github.com"
# The permissions of the token that agent.yaml mints before the wrapper starts.
PERMISSIONS = {
    "actions": "read",
    "checks": "read",
    "contents": "write",
    "issues": "write",
    "pull_requests": "write",
}
REFRESH_SECONDS = 45 * 60
RETRY_SECONDS = 60
MAX_RESUMES = 3
# Claude Code otherwise appends a co-author trailer, which the repository rules forbid.
ATTRIBUTION = {"commit": "", "pr": ""}
HUMAN = "review/human"
# A change here runs with the secrets of CI or steers its agents, so a person reads it.
CI_PATHS = (
    ".github/workflows/",
    ".github/actions/",
    ".github/scripts/",
    ".github/agents/",
    "infra/agent-cli/",
    "scripts/agent/",
)
# GitHub runs a workflow from any pushed branch with the secrets of the repository, so
# only a person pushes a change here.
HELD_PATHS = (".github/workflows/",)
APPLY = "python3 scripts/agent/apply_patch.py"
# The sandbox confines shell commands only, so the tools that write or reach the network
# on their own are off.
UNSANDBOXED_TOOLS = "Edit,Write,NotebookEdit,WebFetch,WebSearch"
DOCKER_SOCKET = "/run/docker.sock"
# The read block re-opens the global Git configuration, which can hold a token.
GLOBAL_GIT_CONFIG = ("~/.gitconfig", "~/.config/git")
# Sandboxed commands never get the logins of the agent CLIs or the secrets of the job.
SECRETS = (
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_AUTH_TOKEN",
    "BLOB_READ_WRITE_TOKEN",
    "CLAUDE_CODE_OAUTH_TOKEN",
    "GH_TOKEN",
    "GITHUB_TOKEN",
    "SYNNAX_LICENSE_KEY",
)


@dataclass(kw_only=True)
class Options:
    prompt: str
    agent: str
    output: str
    model: str | None = None
    max_turns: int | None = None
    timeout_minutes: float = 60
    pr: int | None = None
    title: str | None = None
    labels: list[str] = field(default_factory=list)
    images: list[Path] = field(default_factory=list)
    draft: bool = False
    dry_run: bool = False
    bin: str | None = None
    recipient: Path | None = None
    sandbox: bool = False
    add_dirs: list[Path] = field(default_factory=list)
    app: str | None = None
    app_key_fd: int | None = None
    resume_minutes: int | None = None
    transcript: Path | None = None
    transcript_key: Path | None = None
    patch: Path | None = None
    patch_key: Path | None = None


def parse(argv: Sequence[str], *, env: dict[str, str]) -> Options:
    p = argparse.ArgumentParser(prog="scripts/agent/run")
    prompt = p.add_mutually_exclusive_group(required=True)
    prompt.add_argument("--prompt")
    prompt.add_argument("--prompt-file", type=Path)
    p.add_argument("--agent", choices=AGENTS, default=env.get("AGENT_DEFAULT") or None)
    p.add_argument("--model")
    p.add_argument("--max-turns", type=int)
    p.add_argument("--timeout-minutes", type=int, default=60)
    p.add_argument("--output", choices=OUTPUTS, default="pr")
    p.add_argument("--pr", type=int)
    p.add_argument("--title")
    p.add_argument("--labels", default="")
    p.add_argument("--image", type=Path, action="append", default=[])
    p.add_argument("--draft", action="store_true")
    p.add_argument("--dry-run", action="store_true")
    p.add_argument("--bin", help="path to the agent CLI, if not on PATH")
    p.add_argument("--recipient", type=Path, help="GPG public key file")
    p.add_argument("--sandbox", action="store_true")
    p.add_argument(
        "--add-dir",
        type=Path,
        action="append",
        default=[],
        help="directory the sandboxed agent may read and write",
    )
    p.add_argument("--app", help="client ID of the GitHub App")
    p.add_argument("--app-key-fd", type=int, help="descriptor of the App private key")
    p.add_argument("--resume-minutes", type=int)
    p.add_argument("--transcript", type=Path, help="file for the encrypted output")
    p.add_argument("--transcript-key", type=Path, help="GPG public key file")
    p.add_argument("--patch", type=Path, help="directory for the held change")
    p.add_argument("--patch-key", type=Path, help="GPG public key file")
    a = p.parse_args(argv)
    if a.agent is None:
        p.error("--agent is required when AGENT_DEFAULT is not set")
    if a.agent not in AGENTS:
        p.error(f"AGENT_DEFAULT must be one of {AGENTS}, not {a.agent!r}")
    if a.output == "comment" and a.pr is None:
        p.error("--output comment needs --pr")
    if a.agent == "codex" and a.max_turns is not None:
        p.error("codex has no turn limit: use --timeout-minutes")
    if a.agent == "codex" and a.sandbox:
        p.error("--sandbox runs only Claude Code")
    if a.agent == "codex" and a.resume_minutes is not None:
        p.error("--resume-minutes resumes only Claude Code")
    if a.resume_minutes is not None and a.resume_minutes < 1:
        p.error("--resume-minutes must be at least 1")
    if a.add_dir and not a.sandbox:
        p.error("--add-dir needs --sandbox")
    if a.recipient is not None and a.output != "report":
        p.error("--recipient needs --output report")
    if (a.app is None) != (a.app_key_fd is None):
        p.error("--app and --app-key-fd go together")
    if (a.transcript is None) != (a.transcript_key is None):
        p.error("--transcript and --transcript-key go together")
    if a.transcript is not None and a.recipient is not None:
        p.error("--transcript takes no --recipient: a private agent keeps no output")
    if a.app is not None and a.recipient is not None:
        p.error("--recipient takes no --app: a private agent gets no token")
    if (a.patch is None) != (a.patch_key is None):
        p.error("--patch and --patch-key go together")
    if a.patch is not None and a.output == "report":
        p.error("--patch needs --output pr or comment")
    text = a.prompt if a.prompt is not None else a.prompt_file.read_text()
    if not text.strip():
        p.error("the prompt is empty")
    model = a.model
    if model is None and a.agent == "claude":
        model = env.get("AGENT_MODEL") or CLAUDE_MODEL
    return Options(
        prompt=text.strip(),
        agent=a.agent,
        output=a.output,
        model=model,
        max_turns=a.max_turns,
        timeout_minutes=a.timeout_minutes,
        pr=a.pr,
        title=a.title,
        labels=split_labels(a.labels),
        images=[path.resolve() for path in a.image],
        draft=a.draft,
        dry_run=a.dry_run,
        bin=str(Path(a.bin).resolve()) if a.bin and os.sep in a.bin else a.bin,
        recipient=a.recipient.resolve() if a.recipient else None,
        sandbox=a.sandbox,
        add_dirs=[path.resolve() for path in a.add_dir],
        app=a.app,
        app_key_fd=a.app_key_fd,
        resume_minutes=a.resume_minutes,
        transcript=a.transcript.resolve() if a.transcript else None,
        transcript_key=a.transcript_key.resolve() if a.transcript_key else None,
        patch=a.patch.resolve() if a.patch else None,
        patch_key=a.patch_key.resolve() if a.patch_key else None,
    )


def split_labels(raw: str) -> list[str]:
    return [label.strip() for label in re.split(r"[,\n]", raw) if label.strip()]


def tier_labels(labels: list[str], *, files: Iterable[str]) -> list[str]:
    """Returns labels with review/human as the only review tier when a file is under
    CI_PATHS, and labels as they are otherwise."""
    if not any(f.startswith(CI_PATHS) for f in files):
        return labels
    return [*(label for label in labels if not label.startswith("review/")), HUMAN]


def held_note(
    held: list[str], *, run_id: str | None, check_run_id: str | None, saved: bool
) -> str:
    """Returns the note that tells a person which workflow files the wrapper held back
    and how to push them. check_run_id names the artifact of the change."""
    files = ", ".join(f"`{f}`" for f in held)
    note = f"No agent pushes a workflow file, so this run held back {files}."
    if not saved:
        return f"{note} The run could not save the change, so it is lost."
    if run_id is None:
        return f"{note} The encrypted change is in the patch directory of the run."
    command = " ".join(a for a in (APPLY, run_id, check_run_id) if a)
    return (
        f"{note} A maintainer reviews and pushes it from a checkout of the repository"
        f" with:\n\n```sh\n{command}\n```"
    )


def slug(text: str, *, words: int = 6) -> str:
    tokens = re.findall(r"[a-z0-9]+", text.lower())
    return "-".join(tokens[:words]) or "task"


def branch_name(*, agent: str, title: str, suffix: str) -> str:
    return f"agent/{agent}/{slug(title)}-{suffix}"


def default_title(prompt: str) -> str:
    line = prompt.splitlines()[0].strip().lstrip("/")
    return f"[agent] {line}"[:72]


def skill_prompt(prompt: str, *, root: Path) -> str:
    """Spells out a slash skill for Codex as an instruction to follow its `SKILL.md`."""
    m = re.fullmatch(r"/([\w-]+)(?:\s+(.*))?", prompt, flags=re.DOTALL)
    if m is None:
        return prompt
    skill = Path(".agents/skills") / m[1] / "SKILL.md"
    if not (root / skill).is_file():
        return prompt
    args = f" Arguments: {m[2]}" if m[2] else ""
    return f"Follow the instructions in `{skill}`.{args}"


def instructions(opts: Options, *, out: Path) -> str:
    lines = [
        "You run headless in CI. Nobody answers questions: decide and proceed.",
        "Other jobs run on this host as your user. Stop only the processes you"
        " started, by PID, never by name or pattern (`pkill`, `killall`).",
    ]
    if opts.sandbox:
        dirs = ", ".join(f"`{d}`" for d in (out, *opts.add_dirs))
        lines += [
            "Your shell commands have no network. Edit, Write, WebFetch, and WebSearch"
            f" are off: write files with shell commands, under `{out}`.",
            f"Outside the repo, you can read only {dirs}. Name each path in full,"
            " and do not use `cd` or `xargs`: Claude Code refuses `xargs` and a path"
            " in `$PWD` or `$TMPDIR`, and can refuse a relative path or inline code"
            " after a `cd`.",
        ]
    if opts.dry_run:
        lines.append("This is a dry run: never push, open a PR, or comment on GitHub.")
    elif opts.output != "report":
        lines += [
            "Never push, open a PR, or comment on GitHub: the wrapper does that.",
            "The wrapper pushes no change under `.github/workflows/`: it saves it for a"
            " maintainer to push.",
            f"Save screenshots worth showing (PNG, JPEG, GIF) to `{out}/images/`.",
        ]
    if opts.pr is not None and opts.output != "report":
        lines += [
            "Commit your work on the current branch: it is pushed to the PR.",
            "Your final message is posted as a PR comment. Keep it short.",
        ]
    elif opts.output == "pr":
        lines += [
            "Before you start, and again before you commit, look for an open PR that"
            " changes the same files: `gh pr list --limit 200 --json number,files --jq"
            """ '.[] | select(any(.files[]; .path == "<file>")) | .number'`."""
            " When one makes the same change, write its number to"
            f" `{out}/duplicate.txt` and stop: the wrapper then opens no PR.",
            "Commit your work on the current branch with short messages.",
            f"Write a PR title to `{out}/title.txt` (`SY-####: Sentence case`).",
            f"Write the PR description to `{out}/description.md`: what changed and"
            " why, short.",
            f"Write the text of its Performance section to `{out}/performance.md`: the"
            " measured cost on the changed paths, or why no runtime code path changes."
            " Leave it out of the description.",
            f"Write the Linear issue key (SY-####), if any, to `{out}/issue.txt`.",
            f"Write one review tier label (see CONTRIBUTING.md) to `{out}/labels.txt`.",
        ]
    elif opts.recipient is not None:
        lines.append(
            "Your final message is a private report. If your instructions ask for"
            f" `{out}/report.md`, that file replaces it. Never commit, push, or write"
            " to GitHub or any other service."
        )
    else:
        lines.append(
            "Your final message is the report. Keep it short. If your instructions ask"
            f" for `{out}/report.md`, that file replaces it."
        )
    return "\n".join(f"- {line}" for line in lines)


def claude_settings(opts: Options, *, out: Path) -> dict[str, Any]:
    if not opts.sandbox:
        return {"attribution": ATTRIBUTION}
    sandbox = {
        "enabled": True,
        "failIfUnavailable": True,
        "allowUnsandboxedCommands": False,
        # Without strictAllowlist, a skipped permission check allows any host.
        "network": {"strictAllowlist": True, "allowedDomains": []},
        "filesystem": {"denyRead": [DOCKER_SOCKET, *GLOBAL_GIT_CONFIG]},
        "credentials": {"envVars": [{"name": n, "mode": "deny"} for n in SECRETS]},
    }
    # The home directories hold the runner registrations, the logins, and the tokens of
    # the other jobs on the machine. Claude Code loads skills from an --add-dir
    # directory, which a sandboxed command can write, but not from these.
    permissions = {
        "blockReadsOutsideWorkingDirectories": True,
        "additionalDirectories": [str(out), *map(str, opts.add_dirs)],
    }
    return {"attribution": ATTRIBUTION, "permissions": permissions, "sandbox": sandbox}


def agent_command(
    opts: Options,
    *,
    out: Path,
    session: str | None = None,
    resume: bool = False,
) -> list[str]:
    """Returns the CLI command that reads its prompt on stdin. For Claude Code, session
    names the session to start, or with resume, the session to go on with."""
    if opts.agent == "claude":
        cmd = [opts.bin or "claude", "-p", "--output-format", "stream-json"]
        cmd += ["--verbose", "--dangerously-skip-permissions"]
        if session is not None:
            cmd += ["--resume" if resume else "--session-id", session]
        if opts.sandbox:
            cmd += ["--disallowedTools", UNSANDBOXED_TOOLS]
        cmd += ["--settings", json.dumps(claude_settings(opts, out=out))]
        if opts.max_turns is not None:
            cmd += ["--max-turns", str(opts.max_turns)]
    else:
        cmd = [
            opts.bin or "codex",
            "exec",
            "--dangerously-bypass-approvals-and-sandbox",
        ]
        cmd += ["--output-last-message", str(out / "last-message.md")]
    if opts.model:
        cmd += ["--model", opts.model]
    # Codex reads stdin only with no prompt or `-`. Claude Code reads it with no prompt.
    return cmd if opts.agent == "claude" else [*cmd, "-"]


def lower_headings(text: str) -> str:
    """Turns each level 1 or 2 heading outside a code block into a level 3 one, since
    such a heading in the text of a section would end the section."""
    lines = text.split("\n")
    fenced = False
    for i, line in enumerate(lines):
        if line.lstrip().startswith("```"):
            fenced = not fenced
        elif not fenced:
            lines[i] = re.sub(r"\A#{1,2}(?=\s)", "###", line)
    return "\n".join(lines)


def split_template(description: str, performance: str) -> tuple[str, str]:
    """Returns the description without the template sections that an agent copied into
    it, and the performance text, which comes from the copy when there is none."""
    copied = re.match(
        r"\A#+ Linear issue[ \t]*\n.*?^(?=#+ Description[ \t]*$)",
        description,
        flags=re.DOTALL | re.MULTILINE,
    )
    if copied:
        description = description[copied.end() :]
    if not re.match(r"#+ Description[ \t]*$", description, flags=re.MULTILINE):
        return description, performance
    sections: dict[str, list[str]] = {"": []}
    name = ""
    fenced = False
    for line in description.split("\n")[1:]:
        if line.lstrip().startswith("```"):
            fenced = not fenced
        elif not fenced and re.match(r"#{1,2}\s", line):
            name = line.lstrip("#").strip()
            if name in ("Performance", "Review tier"):
                sections.setdefault(name, [])
                continue
            name = ""
        sections[name].append(line)
    copy = "\n".join(sections.get("Performance", [])).strip()
    return "\n".join(sections[""]).strip(), performance or copy


def render_body(
    template: str,
    *,
    issue: str,
    description: str,
    performance: str,
    labels: list[str],
    extra: str = "",
) -> str:
    """Fills the template. Extra text, such as pictures, goes after the description."""
    body = re.sub(r"<!--.*?-->\n?", "", template, flags=re.DOTALL)
    link = f"[{issue}]({LINEAR_URL}{issue})" if issue else "None"
    body = body.replace("[SY-####](<>)", link)
    description, performance = split_template(description, performance)
    performance = re.sub(r"\A#+ Performance[ \t]*(\n\s*|\Z)", "", performance)
    performance = lower_headings(performance)
    description = lower_headings(description)
    description = "\n\n".join(p for p in (description, extra) if p)
    tiers = ", ".join(f"`{label}`" for label in labels if label.startswith("review/"))
    # From the last section to the first, so each heading found is the template's, not
    # one in the agent's text.
    body = body.replace("## Review tier\n", f"## Review tier\n\n{tiers}\n", 1)
    body = body.replace("## Performance\n", f"## Performance\n\n{performance}\n", 1)
    body = body.replace("## Description\n", f"## Description\n\n{description}\n", 1)
    return re.sub(r"\n{3,}", "\n\n", body).strip() + "\n"


def image_markdown(paths: list[Path], urls: list[str]) -> str:
    pairs = zip(paths, urls, strict=True)
    return "\n\n".join(f"![{path.name}]({url})" for path, url in pairs)


def read(path: Path) -> str:
    return path.read_text().strip() if path.is_file() else ""


@dataclass(kw_only=True)
class Runner:
    """Executes commands, and only prints the ones that write to GitHub in a dry run."""

    dry_run: bool
    env: dict[str, str]

    def run(self, cmd: list[str], *, writes: bool = False) -> str:
        if writes and self.dry_run:
            print("dry run:", " ".join(cmd[:6]), file=sys.stderr)
            return ""
        done = subprocess.run(
            cmd, check=True, text=True, stdout=subprocess.PIPE, env=self.env
        )
        return done.stdout.strip()


def run_agent(
    cmd: list[str],
    *,
    prompt: str,
    env: dict[str, str],
    seconds: float,
    quiet: bool = False,
) -> tuple[int, str]:
    """Runs the agent on prompt in its own process group and returns its exit code and
    stdout. quiet discards its stderr. The prompt goes on stdin, not the command line:
    the jobs of a host share one user, so a `pkill -f` in one job matches the command
    lines of the others.

    On a timeout or an interrupt, kills the whole group, so no build or server it
    started outlives it. A TimeoutExpired holds the stdout up to the kill as its
    output.
    """
    proc = subprocess.Popen(
        cmd,
        env=env,
        text=True,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL if quiet else None,
        start_new_session=True,
    )
    try:
        stdout, _ = proc.communicate(input=prompt, timeout=seconds)
    except BaseException as e:
        if sys.platform == "win32":
            proc.kill()
        else:
            os.killpg(proc.pid, signal.SIGKILL)
        stdout, _ = proc.communicate()
        if isinstance(e, subprocess.TimeoutExpired):
            e.output = stdout
        raise
    return proc.returncode, stdout


class UsageLimit(Exception):
    """The agent stopped at the usage limit of its login, which resets at until, in
    Unix seconds."""

    def __init__(self, until: int) -> None:
        super().__init__(f"usage limit until {until}")
        self.until = until


class LoginRejected(Exception):
    """Claude rejected the token of the agent's login: it was revoked, expired, or is
    invalid. The agent started at started, in Unix seconds."""

    def __init__(self, message: str, *, started: int) -> None:
        super().__init__(message)
        self.started = started


def refusal(events: Iterable[dict[str, Any]]) -> tuple[int | None, bool]:
    """Returns the reset time of the usage limit that rejected a Claude Code
    stream-json run, if any, and whether Claude rejected the token of its login."""
    until, rejected = None, False
    for event in events:
        if event["type"] == "rate_limit_event":
            info = event["rate_limit_info"]
            until = info.get("resetsAt") if info["status"] == "rejected" else None
        elif event["type"] == "assistant":
            rejected |= event.get("error") == "authentication_failed"
    return until, rejected


def stream_events(stream: str) -> list[dict[str, Any]]:
    """Returns the events of a Claude Code stream-json run."""
    # Not splitlines: an event can quote a file that holds \x85 or \u2028.
    return [json.loads(line) for line in stream.split("\n") if line.strip()]


def claude_result(events: list[dict[str, Any]]) -> tuple[str, bool, int | None, bool]:
    """Returns the final message of a Claude Code stream-json run, whether the run
    failed, and its refusal."""
    message, failed = "", True
    for event in events:
        if event["type"] == "result":
            message, failed = event.get("result", ""), event["is_error"]
    return message, failed, *refusal(events)


# The API error codes of a Claude Code assistant event, as of Claude Code 2.1.336.
API_ERRORS = frozenset(
    {
        "authentication_failed",
        "oauth_org_not_allowed",
        "account_on_hold",
        "verification_required",
        "billing_error",
        "rate_limit",
        "overloaded",
        "invalid_request",
        "model_not_found",
        "server_error",
        "unknown",
        "max_output_tokens",
        "cloud_credential_error",
    }
)


# The codes that Claude Code itself gives a permission denial outside auto mode, as of
# Claude Code 2.1.336. Any other code comes from a host's hook.
DENIALS = frozenset(
    {
        "outside_reads_blocked",
        "classifier_transcript_too_long",
        "memory_paused",
        "call_got_no_result",
        "save_held_by_check",
    }
)


# The token counts of the usage of a Claude Code result event.
TOKENS = (
    "input_tokens",
    "cache_read_input_tokens",
    "cache_creation_input_tokens",
    "output_tokens",
)


def token_use(tokens: Counter[str]) -> str:
    if not tokens:
        return ""
    read = tokens["cache_read_input_tokens"]
    total = tokens["input_tokens"] + read + tokens["cache_creation_input_tokens"]
    share = f", cache read {round(100 * read / total)}% of input" if total else ""
    return (
        f" Tokens: {tokens['input_tokens']:,} input, {read:,} cache read,"
        f" {tokens['cache_creation_input_tokens']:,} cache write,"
        f" {tokens['output_tokens']:,} output{share}."
    )


def run_summary(
    events: list[dict[str, Any]], *, minutes_left: int | None = None
) -> str:
    """Returns how a Claude Code stream-json run ended, in counts and names that quote
    none of its text, so a private run can print it to a public log. A tool that
    Claude Code did not offer, an unknown API error, or a denial with no fixed code
    shows as "other", because the model writes the tool name. minutes_left is what the
    run left of its budget.

    A run that waits for a background task gives a result event each time it ends its
    turn. The turns, seconds, and tokens are the sums of all of them, and the rest comes
    from the last. A token count that is not an integer is left out."""
    model = ""
    offered: set[str] = set()
    calls: Counter[str] = Counter()
    failures: Counter[str] = Counter()
    denials: Counter[str] = Counter()
    tools: dict[str, str] = {}
    errors: list[str] = []
    end: dict[str, Any] = {}
    turns, ms = 0, 0
    tokens: Counter[str] = Counter()
    for event in events:
        kind, subtype = event["type"], event.get("subtype")
        if kind == "system" and subtype == "init":
            offered = set(event["tools"])
            model = event.get("model") or ""
        elif kind == "system" and subtype == "permission_denied":
            tool = event["tool_name"] if event["tool_name"] in offered else "other"
            code = event.get("decision_reason_code")
            denials[f"{tool} ({code if code in DENIALS else 'other'})"] += 1
        elif kind == "result":
            end = event
            turns += event.get("num_turns", 0)
            ms += event.get("duration_ms", 0)
            usage = event.get("usage")
            if isinstance(usage, dict):
                for key in TOKENS:
                    if type(n := usage.get(key)) is int:
                        tokens[key] += n
        elif kind == "assistant" and event.get("error"):
            errors.append(event["error"] if event["error"] in API_ERRORS else "other")
        if kind not in ("assistant", "user"):
            continue
        content = event["message"]["content"]
        for block in content if isinstance(content, list) else []:
            if block.get("type") == "tool_use":
                name = block["name"] if block["name"] in offered else "other"
                tools[block["id"]] = name
                calls[name] += 1
            elif block.get("type") == "tool_result" and block.get("is_error"):
                failures[tools.get(block["tool_use_id"], "other")] += 1
    used = ", ".join(
        f"{name} {n}" + (f" ({failures[name]} failed)" if failures[name] else "")
        for name, n in sorted(calls.items())
    )
    stop = f" (stop reason {end['stop_reason']})" if end.get("stop_reason") else ""
    ended = (
        f"ended with {end.get('subtype', 'no subtype')}{stop} after"
        f" {turns} turns and {ms // 1000} s"
        if end
        else "ended with no result"
    )
    denied = ", ".join(f"{name} {n}" for name, n in sorted(denials.items()))
    cost = end.get("total_cost_usd")
    final = "".join(
        (
            f" Cost: ${cost:.2f}." if isinstance(cost, int | float) else "",
            token_use(tokens),
            f" Final message: {len(end.get('result') or '')} characters."
            if end
            else "",
            f" Budget left: {minutes_left} min." if minutes_left is not None else "",
        )
    )
    return (
        f"Claude Code{f' ({model})' if model else ''} {ended}."
        f" Tools: {used or 'none'}. Denied: {denied or 'none'}."
        f" API errors: {', '.join(errors) or 'none'}.{final}"
    )


def log_summary(events: list[dict[str, Any]]) -> None:
    """Prints run_summary to stderr and the step summary, with the minutes the run
    left before AGENT_DEADLINE. An event that the summary cannot read prints only the
    type of its error, so a change to Claude Code's stream never fails the agent."""
    deadline = os.environ.get("AGENT_DEADLINE")
    left = max(0, (int(deadline) - int(time.time())) // 60) if deadline else None
    try:
        summary = run_summary(events, minutes_left=left)
    except (KeyError, TypeError, AttributeError) as e:
        summary = f"Could not summarize how Claude Code ended: {type(e).__name__}."
    print(summary, file=sys.stderr)
    if path := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(path, "a", encoding="utf-8") as f:
            f.write(summary + "\n\n")


def run_cli(
    opts: Options,
    cmd: list[str],
    *,
    prompt: str,
    env: dict[str, str],
    quiet: bool = False,
    seconds: float | None = None,
    streams: list[str] | None = None,
) -> str:
    """Runs the agent CLI on prompt for seconds, or --timeout-minutes when None, and
    returns its final message on stdout. Prints how a Claude Code run ended to stderr
    and the step summary. Appends the CLI output to streams, even when the run times
    out.

    Raises UsageLimit when Claude Code fails at a usage limit, LoginRejected when
    Claude rejects its token, and CalledProcessError on any other failure.
    """
    started = int(time.time())
    try:
        if seconds is None:
            seconds = opts.timeout_minutes * 60
        code, stdout = run_agent(
            cmd, prompt=prompt, env=env, seconds=seconds, quiet=quiet
        )
    except subprocess.TimeoutExpired as e:
        if streams is not None and isinstance(e.output, str):
            streams.append(e.output)
        if opts.agent == "claude" and isinstance(e.output, str):
            # The kill can cut the last line.
            stream = e.output[: e.output.rfind("\n") + 1]
            log_summary(stream_events(stream))
        raise
    if streams is not None:
        streams.append(stdout)
    if opts.agent != "claude":
        if code != 0:
            raise subprocess.CalledProcessError(code, cmd[:1])
        return stdout
    events = stream_events(stdout)
    log_summary(events)
    message, failed, until, rejected = claude_result(events)
    if failed and until is not None:
        raise UsageLimit(until)
    if failed and rejected:
        raise LoginRejected(message, started=started)
    if code != 0 or failed:
        raise subprocess.CalledProcessError(code, cmd[:1], output=message)
    return message


def resume_prompt(minutes: int) -> str:
    return (
        f"{minutes} minutes are left before this session stops. Go on with the task:"
        " take the next item you have not done, as your instructions say. Stop only"
        " when nothing is left or your instructions say to stop. End with the report of"
        " the whole session."
    )


def run_session(
    opts: Options,
    *,
    prompt: str,
    out: Path,
    env: dict[str, str],
    quiet: bool = False,
    streams: list[str] | None = None,
) -> str:
    """Runs the agent on prompt within --timeout-minutes and returns its final
    message. With --resume-minutes, resumes the session while more than that many
    minutes are left, at most MAX_RESUMES times. A resume that fails or times out
    ends the session with the message of the last run that finished. Raises as
    run_cli does for the first run, and on a usage limit or a rejected login. Appends
    the output of each run to streams."""
    deadline = time.monotonic() + opts.timeout_minutes * 60
    session = str(uuid.uuid4()) if opts.resume_minutes is not None else None
    cmd = agent_command(opts, out=out, session=session)
    message = run_cli(opts, cmd, prompt=prompt, env=env, quiet=quiet, streams=streams)
    if opts.resume_minutes is None:
        return message
    for _ in range(MAX_RESUMES):
        left = deadline - time.monotonic()
        if left <= opts.resume_minutes * 60:
            break
        print(f"The agent stopped with {left // 60:.0f} minutes left.", file=sys.stderr)
        cmd = agent_command(opts, out=out, session=session, resume=True)
        try:
            message = run_cli(
                opts,
                cmd,
                prompt=resume_prompt(int(left // 60)),
                env=env,
                quiet=quiet,
                seconds=left,
                streams=streams,
            )
        except (subprocess.TimeoutExpired, subprocess.CalledProcessError) as e:
            print(f"The resumed session did not finish: {e!r}", file=sys.stderr)
            break
    return message


def private_env(env: dict[str, str], *, out: Path) -> dict[str, str]:
    """Returns env with no GitHub or Blob token or step output files, and with the CLI
    state of the agent in out, so no later job on the runner can read the session. Both
    CLIs use the seat's login in place, so a refresh by any job on the seat reaches
    all."""
    claude, codex = out / "claude", out / "codex"
    claude.mkdir()
    codex.mkdir()
    # Codex writes a refresh to the target of a linked login, under a lock beside it.
    seat_codex = Path(env.get("CODEX_HOME") or Path.home() / ".codex")
    if (seat_codex / "auth.json").is_file():
        (codex / "auth.json").symlink_to(seat_codex / "auth.json")
    if (seat_codex / "config.toml").is_file():
        shutil.copy(seat_codex / "config.toml", codex / "config.toml")
    # Claude Code keeps its login, and the lock that guards a refresh, in this store.
    store = "CLAUDE_SECURESTORAGE_CONFIG_DIR"
    seat_claude = (
        env.get(store, env.get("CLAUDE_CONFIG_DIR")) or Path.home() / ".claude"
    )
    hidden = {
        "GH_TOKEN",
        "GITHUB_TOKEN",
        "BLOB_READ_WRITE_TOKEN",
        "GITHUB_OUTPUT",
        "GITHUB_STEP_SUMMARY",
    }
    kept = {k: v for k, v in env.items() if k not in hidden}
    return {
        **kept,
        "CLAUDE_CONFIG_DIR": str(claude),
        store: str(seat_claude),
        "CODEX_HOME": str(codex),
    }


def encrypt(data: str | bytes, *, recipient: Path) -> str:
    """Encrypts data to the GPG public key file recipient, as ASCII armor."""
    with tempfile.TemporaryDirectory() as home:
        cmd = ["gpg", "--homedir", home, "--batch", "--armor", "--trust-model"]
        cmd += ["always", "--recipient-file", str(recipient), "--encrypt"]
        raw = data.encode() if isinstance(data, str) else data
        done = subprocess.run(cmd, input=raw, capture_output=True)
    if done.returncode != 0:
        error = done.stderr.decode(errors="replace").strip()
        raise RuntimeError(f"gpg failed: {error}")
    return done.stdout.decode()


def upload(
    paths: list[Path], *, prefix: str, token: str, api: str, backoff: float = 1
) -> list[str]:
    """Stores paths as public Vercel Blob objects under prefix and returns their URLs.

    Names each object by the SHA-256 of its content, so a rerun rewrites the same bytes.
    Retries a 5xx reply or a network error three times, after backoff seconds and then
    double that each time. Raises HTTPError when the Blob API rejects an upload, and
    URLError or TimeoutError when it stays unreachable.
    """
    urls = []
    for path in paths:
        data = path.read_bytes()
        name = f"{prefix}/{hashlib.sha256(data).hexdigest()}{path.suffix.lower()}"
        kind = mimetypes.guess_type(path.name)[0] or "application/octet-stream"
        req = urllib.request.Request(
            f"{api}/?{urllib.parse.urlencode({'pathname': name})}",
            data=data,
            method="PUT",
            headers={
                "authorization": f"Bearer {token}",
                "x-api-version": BLOB_API_VERSION,
                "x-vercel-blob-access": "public",
                "x-content-type": kind,
                "x-add-random-suffix": "0",
                "x-allow-overwrite": "1",
            },
        )
        urls.append(_put(req, backoff=backoff))
    return urls


def _put(req: urllib.request.Request, *, backoff: float, attempts: int = 4) -> str:
    for attempt in range(attempts - 1):
        try:
            return _send(req)
        except urllib.error.HTTPError as e:
            if e.code < 500:
                raise
        except (urllib.error.URLError, TimeoutError):
            pass
        time.sleep(backoff * 2**attempt)
    return _send(req)


def _send(req: urllib.request.Request) -> str:
    with urllib.request.urlopen(req, timeout=60) as res:
        return str(json.load(res)["url"])


def find_images(opts: Options, *, out: Path) -> list[Path]:
    found = sorted((out / "images").glob("*")) if (out / "images").is_dir() else []
    images = [*opts.images, *found]
    return [p for p in images if p.suffix.lower() in IMAGE_SUFFIXES]


def write_report(env: dict[str, str], report: str) -> None:
    """Writes report to the step summary and the `report` step output."""
    if path := env.get("GITHUB_STEP_SUMMARY"):
        with open(path, "a", encoding="utf-8") as f:
            f.write(report + "\n")
    write_output(env, name="report", value=report)


def write_output(env: dict[str, str], *, name: str, value: str) -> None:
    """Appends a step output, in the delimited form that allows several lines."""
    if path := env.get("GITHUB_OUTPUT"):
        delimiter = f"EOF_{secrets.token_hex(8)}"
        with open(path, "a") as f:
            f.write(f"{name}<<{delimiter}\n{value}\n{delimiter}\n")


def run_url(env: dict[str, str]) -> str:
    if "GITHUB_RUN_ID" not in env:
        return ""
    server = env.get("GITHUB_SERVER_URL", "https://github.com")
    return f"{server}/{env['GITHUB_REPOSITORY']}/actions/runs/{env['GITHUB_RUN_ID']}"


def git_identity(env: dict[str, str]) -> dict[str, str]:
    name, email = env.get("AGENT_GIT_NAME"), env.get("AGENT_GIT_EMAIL")
    if not name or not email:
        return env
    return {
        **env,
        "GIT_AUTHOR_NAME": name,
        "GIT_AUTHOR_EMAIL": email,
        "GIT_COMMITTER_NAME": name,
        "GIT_COMMITTER_EMAIL": email,
    }


def _b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def sign(data: bytes, *, key: bytes) -> bytes:
    """Signs data with RSA SHA-256 through openssl. The PEM key reaches openssl through
    a pipe, never a file or an environment."""
    read_end, write_end = os.pipe()
    # A PEM key fits in the pipe buffer, so the write cannot block.
    with os.fdopen(write_end, "wb") as w:
        w.write(key)
    try:
        cmd = ["openssl", "dgst", "-sha256", "-sign", f"/dev/fd/{read_end}"]
        done = subprocess.run(
            cmd, input=data, capture_output=True, pass_fds=(read_end,), check=True
        )
    finally:
        os.close(read_end)
    return done.stdout


def app_jwt(client_id: str, *, key: bytes, now: int) -> str:
    """Returns a JSON Web Token that authenticates as the GitHub App until nine minutes
    after now, in Unix seconds."""
    header = _b64url(json.dumps({"alg": "RS256", "typ": "JWT"}).encode())
    # Backdated, since GitHub rejects a token issued later than its own clock.
    claims = {"iat": now - 60, "exp": now + 540, "iss": client_id}
    payload = f"{header}.{_b64url(json.dumps(claims).encode())}"
    return f"{payload}.{_b64url(sign(payload.encode(), key=key))}"


@dataclass(kw_only=True)
class App:
    """A GitHub App installed on repo, as `owner/name`."""

    client_id: str
    key: bytes
    repo: str
    api: str = GITHUB_API

    def mint(self) -> str:
        """Returns a new installation token for repo alone, with PERMISSIONS. Raises
        HTTPError when GitHub rejects the App."""
        jwt = app_jwt(self.client_id, key=self.key, now=int(time.time()))
        installation = self._call(f"/repos/{self.repo}/installation", jwt=jwt)["id"]
        body = {"repositories": [self.repo.split("/")[1]], "permissions": PERMISSIONS}
        path = f"/app/installations/{installation}/access_tokens"
        return str(self._call(path, jwt=jwt, body=body)["token"])

    def _call(self, path: str, *, jwt: str, body: Any = None) -> Any:
        req = urllib.request.Request(
            f"{self.api}{path}",
            data=None if body is None else json.dumps(body).encode(),
            headers={
                "accept": "application/vnd.github+json",
                "authorization": f"Bearer {jwt}",
                "x-github-api-version": "2022-11-28",
            },
        )
        with urllib.request.urlopen(req, timeout=60) as res:
            return json.load(res)


def keep_token(
    app: App,
    *,
    path: Path,
    masked: bool,
    refresh: float = REFRESH_SECONDS,
    retry: float = RETRY_SECONDS,
) -> Callable[[], None]:
    """Writes a new token of app to path, then starts a thread that replaces it every
    refresh seconds, and retry seconds after a failed attempt. masked prints each token
    to stdout as a GitHub Actions mask command first, so no log shows it.

    Returns a function that stops the thread and waits for it. Stop it before any other
    write to stdout, which could split a mask command. Raises when the first mint
    fails.
    """

    def write() -> None:
        token = app.mint()
        if masked:
            print(f"::add-mask::{token}", flush=True)
        staged = path.with_name(f"{path.name}.new")
        staged.write_text(token)
        staged.replace(path)

    def loop() -> None:
        wait = refresh
        while not stop.wait(wait):
            try:
                write()
                wait = refresh
            except (OSError, ValueError, KeyError, http.client.HTTPException) as e:
                print(f"Failed to refresh the App token: {e!r}", file=sys.stderr)
                wait = retry

    def halt() -> None:
        stop.set()
        thread.join()

    write()
    stop = threading.Event()
    thread = threading.Thread(target=loop, daemon=True)
    thread.start()
    return halt


def gh_auth(env: dict[str, str], *, token: Path) -> dict[str, str]:
    """Returns env with a `gh` first on PATH that runs the real one with the token in
    the file token, read again on every call."""
    gh = shutil.which("gh", path=env.get("PATH"))
    if gh is None:
        sys.exit("gh is not on PATH")
    bin_dir = token.parent / "bin"
    bin_dir.mkdir(exist_ok=True)
    shim = bin_dir / "gh"
    shim.write_text(
        f"#!/bin/sh\nGH_TOKEN=$(cat {shlex.quote(str(token))})\nexport GH_TOKEN\n"
        f'exec {shlex.quote(gh)} "$@"\n'
    )
    shim.chmod(0o755)
    return {**env, "PATH": f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"}


def git_auth(env: dict[str, str], *, token: Path) -> dict[str, str]:
    """Returns env with Git authenticating to GitHub with the token in the file token,
    read again on every call, through the environment only."""
    helper = (
        '!f() { test "$1" = get && echo username=x-access-token'
        f' && echo "password=$(cat {shlex.quote(str(token))})"; }}; f'
    )
    key = "credential.https://github.com.helper"
    return {
        **env,
        "GIT_CONFIG_COUNT": "2",
        # The empty helper drops the helpers of the system and user configuration.
        "GIT_CONFIG_KEY_0": key,
        "GIT_CONFIG_VALUE_0": "",
        "GIT_CONFIG_KEY_1": key,
        "GIT_CONFIG_VALUE_1": helper,
    }


def main(argv: Sequence[str]) -> int:
    try:
        return deliver(argv)
    except UsageLimit as e:
        write_output(dict(os.environ), name="limited-until", value=str(e.until))
        print(f"The agent reached the usage limit of its login: {e}", file=sys.stderr)
        return LIMITED
    except LoginRejected as e:
        write_output(dict(os.environ), name="login-broken", value=str(e.started))
        print(f"Claude rejected the token of the agent's login: {e}", file=sys.stderr)
        return REJECTED


def deliver(argv: Sequence[str]) -> int:
    env = git_identity(dict(os.environ))
    opts = parse(argv, env=env)
    pushes = opts.output != "report"
    if pushes and not opts.dry_run:
        if not env.get("AGENT_GIT_NAME") or not env.get("AGENT_GIT_EMAIL"):
            sys.exit("AGENT_GIT_NAME and AGENT_GIT_EMAIL must name the bot identity")
        if not env.get("BLOB_READ_WRITE_TOKEN"):
            sys.exit("BLOB_READ_WRITE_TOKEN must hold the Vercel Blob read-write token")
    root = Path(
        subprocess.check_output(
            ["git", "rev-parse", "--show-toplevel"], text=True
        ).strip()
    )
    os.chdir(root)
    if pushes and subprocess.check_output(["git", "status", "--porcelain"], text=True):
        sys.exit("The checkout has uncommitted changes, which would ship with the PR")
    if opts.transcript_key is not None:
        try:
            encrypt("", recipient=opts.transcript_key)
        except RuntimeError as e:
            sys.exit(f"--transcript-key cannot encrypt: {e}")
    # The runner deletes RUNNER_TEMP after each job, even a cancelled one.
    out = Path(tempfile.mkdtemp(prefix="agent-", dir=env.get("RUNNER_TEMP")))
    (out / "images").mkdir()
    repo = env.get("GITHUB_REPOSITORY", "synnaxlabs/synnax")
    gh_env = git_env = env
    stop_refresh: Callable[[], None] | None = None
    if opts.app is not None and opts.app_key_fd is not None:
        with open(opts.app_key_fd, "rb") as f:
            key = f.read()
        api = env.get("GITHUB_API_URL", GITHUB_API)
        app = App(client_id=opts.app, key=key, repo=repo, api=api)
        # Apart from out, which the agent knows.
        app_dir = Path(tempfile.mkdtemp(prefix="app-", dir=env.get("RUNNER_TEMP")))
        token_file = app_dir / "token"
        masked = env.get("GITHUB_ACTIONS") == "true"
        stop_refresh = keep_token(app, path=token_file, masked=masked)
        gh_env = gh_auth(env, token=token_file)
        git_env = git_auth(gh_env, token=token_file)
    r = Runner(dry_run=opts.dry_run, env=git_env)

    head = ""
    if opts.pr is not None:
        view = r.run(
            [
                "gh",
                "pr",
                "view",
                str(opts.pr),
                "--json",
                "headRefName,isCrossRepository",
                "--jq",
                '"\\(.headRefName) \\(.isCrossRepository)"',
            ],
        )
        head, cross = view.split()
        if cross == "true":
            sys.exit(f"PR #{opts.pr} is from a fork: the agent cannot run on it")
        r.run(["gh", "pr", "checkout", str(opts.pr)])
    elif opts.output == "pr":
        topic = opts.title or opts.prompt.splitlines()[0]
        head = branch_name(agent=opts.agent, title=topic, suffix=secrets.token_hex(3))
        r.run(["git", "switch", "--quiet", "-c", head])
    start = r.run(["git", "rev-parse", "HEAD"])

    prompt = (
        opts.prompt if opts.agent == "claude" else skill_prompt(opts.prompt, root=root)
    )
    prompt = f"{prompt}\n\nHow to deliver:\n{instructions(opts, out=out)}"
    if opts.recipient is not None:
        try:
            agent_env = {**private_env(env, out=out), "AGENT_OUT_DIR": str(out)}
            try:
                stdout = run_session(
                    opts, prompt=prompt, out=out, env=agent_env, quiet=True
                )
            except BaseException:
                # A run cut short still delivers the findings written so far.
                if partial := read(out / "report.md"):
                    write_output(
                        env,
                        name="report",
                        value=encrypt(partial, recipient=opts.recipient),
                    )
                raise
            message = (
                read(out / "report.md")
                or read(out / "last-message.md")
                or stdout.strip()
            )
            write_output(
                env, name="report", value=encrypt(message, recipient=opts.recipient)
            )
        finally:
            shutil.rmtree(out)
        return 0
    # A report agent delivers its own work, so it gets Git push access as the App.
    report = opts.output == "report" and not opts.dry_run
    agent_env = git_env if report else gh_env
    agent_env = {**agent_env, "AGENT_OUT_DIR": str(out)}
    streams: list[str] = []
    try:
        stdout = run_session(
            opts, prompt=prompt, out=out, env=agent_env, streams=streams
        )
    except BaseException:
        # A run cut short by its time limit or an error still delivers the report file,
        # which names the PRs the agent opened.
        if opts.output == "report" and (partial := read(out / "report.md")):
            write_report(env, partial)
        raise
    finally:
        # The last token lives at least 15 more minutes, which delivery fits in.
        if stop_refresh is not None:
            stop_refresh()
        if opts.transcript is not None and opts.transcript_key is not None:
            # The key worked at start, and a lost transcript must not change how the run
            # ends.
            try:
                opts.transcript.write_text(
                    encrypt("".join(streams), recipient=opts.transcript_key)
                )
            except (RuntimeError, OSError) as e:
                print(f"The transcript was not written: {e}", file=sys.stderr)
    message = read(out / "report.md") or read(out / "last-message.md") or stdout.strip()

    images = find_images(opts, out=out)
    if opts.output == "report":
        write_report(env, message)
        print(message)
        return 0

    footer = f"Agent: {opts.agent}. [Run]({run_url(env)})." if run_url(env) else ""

    duplicate = read(out / "duplicate.txt")
    if opts.output == "pr" and opts.pr is None and duplicate:
        print(f"An open PR already makes this change: {duplicate}\n\n{message}")
        return 0

    if r.run(["git", "status", "--porcelain"]):
        r.run(["git", "add", "--all"])
        msg = read(out / "title.txt") or opts.title or default_title(opts.prompt)
        r.run(["git", "commit", "--quiet", "-m", msg])
    changed = r.run(["git", "rev-parse", "HEAD"]) != start
    if not changed and opts.pr is None:
        print(f"The agent made no changes.\n\n{message}")
        return 0
    # Without rename detection, a move out of a path lists the old path too. Git quotes
    # a path with special characters unless quotePath is off.
    names = ["git", "-c", "core.quotePath=false", "diff", "--no-renames"]
    files = r.run([*names, "--name-only", start, "HEAD"]).splitlines()
    held = [f for f in files if f.startswith(HELD_PATHS)]
    saved = False
    if changed and opts.patch is not None and opts.patch_key is not None:
        # Without renames, as the held list is, so `git apply --include` keeps both
        # sides of a move.
        diff = [*names, "--binary", "--no-ext-diff", "--no-textconv"]
        patch = subprocess.run(
            [*diff, start, "HEAD"], check=True, capture_output=True, env=r.env
        ).stdout
        opts.patch.mkdir(parents=True, exist_ok=True)
        try:
            armor = encrypt(patch, recipient=opts.patch_key)
        except RuntimeError as e:
            print(f"The change was not saved: {e!r}", file=sys.stderr)
        else:
            (opts.patch / "change.patch.asc").write_text(armor)
            info = {"branch": head, "pr": opts.pr, "start": start, "held": held}
            (opts.patch / "change.json").write_text(json.dumps(info, indent=2) + "\n")
            saved = True
    note = ""
    if held:
        note = held_note(
            held,
            run_id=env.get("GITHUB_RUN_ID"),
            check_run_id=env.get("CHECK_RUN_ID"),
            saved=saved,
        )
        # One commit without the held files, since GitHub refuses a push whose commits
        # change a workflow.
        r.run(["git", "reset", "--quiet", "--soft", start])
        r.run(["git", "reset", "--quiet", start, "--", *held])
        if r.run(["git", "diff", "--cached", "--name-only"]):
            msg = read(out / "title.txt") or opts.title or default_title(opts.prompt)
            r.run(["git", "commit", "--quiet", "-m", msg])
        changed = r.run(["git", "rev-parse", "HEAD"]) != start
        write_output(env, name="held", value=note)
        if path := env.get("GITHUB_STEP_SUMMARY"):
            with open(path, "a", encoding="utf-8") as summary:
                summary.write(note + "\n")
        print(note, file=sys.stderr)
        if not changed and opts.pr is None:
            print(f"{note}\n\n{message}")
            return 0
    if changed:
        r.run(["git", "push", "origin", f"HEAD:refs/heads/{head}"], writes=True)

    if opts.dry_run:
        urls = [path.as_uri() for path in images]
    else:
        api = env.get("VERCEL_BLOB_API_URL", BLOB_API)
        token = env["BLOB_READ_WRITE_TOKEN"]
        urls = upload(images, prefix="agent", token=token, api=api)
    pictures = image_markdown(images, urls)

    if opts.pr is not None:
        body = "\n\n".join(p for p in (message, note, pictures, footer) if p)
        body_file = out / "comment.md"
        body_file.write_text(body + "\n")
        r.run(
            ["gh", "pr", "comment", str(opts.pr), "--body-file", str(body_file)],
            writes=True,
        )
        url = f"https://github.com/{repo}/pull/{opts.pr}"
    else:
        title = opts.title or read(out / "title.txt") or default_title(opts.prompt)
        description = read(out / "description.md") or message
        labels = [*opts.labels, *split_labels(read(out / "labels.txt"))]
        labels = list(dict.fromkeys(tier_labels(labels, files=files)))
        issue = read(out / "issue.txt")
        body = render_body(
            TEMPLATE.read_text(),
            issue=issue,
            description=description,
            performance=read(out / "performance.md"),
            labels=labels,
            extra="\n\n".join(p for p in (pictures, footer) if p),
        )
        body_file = out / "body.md"
        body_file.write_text(body)
        cmd = [
            "gh",
            "pr",
            "create",
            "--base",
            BASE,
            "--head",
            head,
            "--title",
            title,
            "--body-file",
            str(body_file),
        ]
        cmd += [arg for label in labels for arg in ("--label", label)]
        if opts.draft:
            cmd.append("--draft")
        url = r.run(cmd, writes=True)
        if opts.dry_run:
            print(f"{title}\n\n{body}", file=sys.stderr)
        if note:
            note_file = out / "held.md"
            note_file.write_text(note + "\n")
            comment = ["gh", "pr", "comment", url, "--body-file", str(note_file)]
            r.run(comment, writes=True)
    write_output(env, name="pr-url", value=url)
    print(url)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
