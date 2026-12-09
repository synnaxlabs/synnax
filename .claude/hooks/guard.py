#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A Claude Code PreToolUse hook that checks each shell command an agent runs.

It reads the hook input on stdin and prints a decision: deny, with the command to use
instead, or ask, for an action that only a maintainer can take. It prints nothing for a
command it lets through. It uses only the standard library, so it runs with no install.
"""

import json
import os
import re
import shlex
import sys
from dataclasses import dataclass, field
from pathlib import Path

SEDOSAUR_START = "<!-- sedosaur_comment -->"
_PUNCT = ";&|()<>\n"
_OPS = re.compile(r"&&|\|\||\|&|;;|&>>?|[<>]+&?|[;&|()\n]")
_ASSIGN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")
_SECRET_NAME = re.compile(r"TOKEN|SECRET|PASSWORD|PASSWD|API_?KEY|PRIVATE|CREDENTIAL")
_SHA = re.compile(r"^[0-9a-f]{7,40}$")
_VARIABLE = re.compile(
    r"(?:^|[\s;&|(])([A-Za-z_]\w*)=(\"[^\"$`]*\"|'[^']*'|[^\s;&|$`(]+)"
)
_SHELLS = {"bash", "sh", "zsh"}
_KEYWORDS = {"do", "then", "else", "elif", "if", "while", "until", "!", "{", "}"}
_PREFIXES = {"sudo", "command", "exec", "time", "nohup", "builtin"}
_SLOTS = {"go-slot", "node-slot", "bazel-slot"}
_MUTATING = {"POST", "PUT", "PATCH", "DELETE"}
_FIELDS = {"-f", "-F", "--field", "--raw-field"}
_READERS = {"cat", "less", "more", "head", "tail", "bat", "nl", "strings", "xxd", "od"}
_READERS |= {"grep", "rg", "awk", "sed", "sort", "base64"}
_SAFE_ENV = {".env.example", ".env.sample", ".env.template", ".env.dist"}
_KEY_FILES = re.compile(
    r"(^|/)(\.env(\.[\w.-]+)?|[^/]*key[^/]*\.pem|[^/]*\.(key|p12|pfx)"
    r"|id_(rsa|ed25519|ecdsa|dsa)|credentials(\.json)?|\.netrc|\.pypirc"
    r"|gh/hosts\.yml|service[-_]account[^/]*\.json)$"
)
_TEST_PATH = re.compile(r"(^|/)(testutil|testdata|fixtures)/|(^|/)test_[^/]*$")


@dataclass
class Segment:
    """One simple command of a shell line, with how its standard output leaves."""

    argv: list[str]
    piped: bool = False
    captured: bool = False
    redirected: bool = False
    slots: set[str] = field(default_factory=set)
    next: "Segment | None" = None

    @property
    def printed(self) -> bool:
        """The standard output reaches the transcript."""
        return not (self.piped or self.captured or self.redirected)


@dataclass
class Line:
    """A parsed shell line."""

    text: str
    cwd: Path
    segments: list[Segment] = field(default_factory=list)
    heredocs: list[str] = field(default_factory=list)
    looped: bool = False

    @property
    def variables(self) -> dict[str, str]:
        """The plain values the line assigns, first assignment first."""
        found: dict[str, str] = {}
        for m in _VARIABLE.finditer(self.text):
            found.setdefault(m[1], m[2].strip("'\""))
        return found


def _strip_heredocs(text: str, docs: list[str]) -> str:
    out: list[str] = []
    lines = text.split("\n")
    i = 0
    while i < len(lines):
        out.append(lines[i])
        for m in re.finditer(r"<<(-?)\s*(['\"]?)([A-Za-z_][\w-]*)\2", lines[i]):
            body: list[str] = []
            i += 1
            while i < len(lines) and lines[i].strip() != m[3]:
                body.append(lines[i])
                i += 1
            docs.append("\n".join(body))
        i += 1
    return "\n".join(out)


def _tokens(text: str) -> list[str]:
    lex = shlex.shlex(text, posix=True, punctuation_chars=_PUNCT)
    lex.whitespace = " \t\r"
    lex.whitespace_split = True
    lex.commenters = ""
    try:
        raw = list(lex)
    except ValueError:
        raw = re.findall(r"[^\s;&|()<>]+|[;&|()<>\n]+", text)
    out: list[str] = []
    for tok in raw:
        if tok and all(c in _PUNCT for c in tok):
            out.extend(_OPS.findall(tok))
        else:
            out.append(tok)
    return out


def _substitutions(word: str) -> list[str]:
    """Returns the commands inside `$(...)` and backticks in one word."""
    found = re.findall(r"`([^`]*)`", word)
    start = word.find("$(")
    while start != -1:
        depth, i = 0, start + 1
        while i < len(word):
            depth += {"(": 1, ")": -1}.get(word[i], 0)
            if depth == 0:
                break
            i += 1
        found.append(word[start + 2 : i])
        start = word.find("$(", i)
    return found


def parse(text: str, cwd: Path) -> Line:
    """Splits a shell line into simple commands."""
    line = Line(text=text, cwd=cwd)
    _parse_into(line, _strip_heredocs(text, line.heredocs), set(), False)
    return line


def _parse_into(line: Line, text: str, slots: set[str], captured: bool) -> None:
    toks = _tokens(text)
    seg = Segment(argv=[], captured=captured)
    prev: Segment | None = None
    # One frame per open parenthesis: the command a substitution sits in, or None for
    # a subshell.
    frames: list[tuple[Segment, Segment | None] | None] = []

    def close(piped: bool) -> None:
        nonlocal seg, prev
        seg.piped = seg.piped or piped
        if _finish(line, seg, slots):
            if prev is not None and prev.piped:
                prev.next = seg
            prev = seg
        seg = Segment(argv=[], captured=seg.captured)

    i = 0
    while i < len(toks):
        tok = toks[i]
        argv = seg.argv
        if not _OPS.fullmatch(tok):
            if tok.startswith("#") and not argv:
                while i < len(toks) and toks[i] != "\n":
                    i += 1
                continue
            if tok != "$":
                argv.append(tok)
            for sub in _substitutions(tok):
                _parse_into(line, sub, slots, True)
        elif tok == "(":
            before = toks[i - 1] if i else ""
            if before.endswith("$") or before in ("<", ">"):
                if argv and argv[-1] in ("<", ">"):
                    argv.pop()
                argv.append("$(...)")
                frames.append((seg, prev))
                seg, prev = Segment(argv=[], captured=True), None
            else:
                close(False)
                frames.append(None)
        elif tok == ")":
            close(False)
            frame = frames.pop() if frames else None
            if frame is not None:
                seg, prev = frame
        elif tok in ("|", "|&"):
            close(True)
        elif "<" in tok or ">" in tok:
            target = toks[i + 1] if i + 1 < len(toks) else ""
            if target == "(":
                argv.append(tok)
                i += 1
                continue
            fd = argv.pop() if argv and argv[-1].isdigit() else ""
            if ">" in tok and fd in ("", "1") and target not in ("2", "&2"):
                seg.redirected = True
            if "&" in tok and fd == "" and tok.startswith("&"):
                seg.redirected = True
            i += 2
            continue
        else:
            close(False)
        i += 1
    close(False)
    for frame in reversed(frames):
        if frame is not None:
            seg, prev = frame
            close(False)


def _finish(line: Line, seg: Segment, slots: set[str]) -> bool:
    """Strips prefixes off a segment and records it. Returns False for an empty one."""
    argv = seg.argv
    seg.slots = set(slots)
    while argv:
        head = os.path.basename(argv[0])
        if head in _KEYWORDS:
            argv.pop(0)
        elif head in ("for", "while", "until", "xargs"):
            line.looped = True
            if head != "xargs":
                return False
            argv.pop(0)
            while argv and argv[0].startswith("-"):
                flag = argv.pop(0)
                if flag in ("-I", "-n", "-P", "-L", "-d") and argv:
                    argv.pop(0)
        elif _ASSIGN.match(argv[0]) or head in _PREFIXES:
            argv.pop(0)
        elif head in _SLOTS:
            seg.slots.add(head)
            argv.pop(0)
        elif head in ("nice", "timeout"):
            argv.pop(0)
            while argv and (argv[0].startswith("-") or argv[0][:1].isdigit()):
                argv.pop(0)
        elif head == "env" and len(argv) > 1:
            argv.pop(0)
            while argv and argv[0].startswith("-"):
                flag = argv.pop(0)
                if flag in ("-u", "-C", "-S") and argv:
                    argv.pop(0)
        elif head in _SHELLS and len(argv) > 2 and re.fullmatch(r"-\w*c\w*", argv[1]):
            _parse_into(line, argv[2], seg.slots, seg.captured)
            return False
        else:
            break
    if not argv:
        return False
    argv[0] = os.path.basename(argv[0])
    line.segments.append(seg)
    return True


def _value(argv: list[str], *names: str) -> str | None:
    """Returns the value of the first option with one of the names, or None."""
    for i, arg in enumerate(argv):
        for name in names:
            if arg == name and i + 1 < len(argv):
                return argv[i + 1]
            if name.startswith("--") and arg.startswith(name + "="):
                return arg[len(name) + 1 :]
    return None


def _expand(line: Line, path: str) -> str:
    def var(m: re.Match[str]) -> str:
        name = m[1] or m[2]
        return line.variables.get(name, os.environ.get(name, m[0]))

    return re.sub(r"\$\{(\w+)\}|\$(\w+)", var, path)


def _read(line: Line, path: str) -> str:
    try:
        p = Path(_expand(line, path)).expanduser()
        p = p if p.is_absolute() else line.cwd / p
        return p.read_text()[:200_000] if p.stat().st_size < 200_000 else ""
    except (OSError, UnicodeDecodeError):
        return ""


def _texts(line: Line, seg: Segment) -> str:
    """Returns the text a gh command sends: inline values, heredocs, and files."""
    parts = [line.text, *line.heredocs]
    argv = seg.argv
    for i, arg in enumerate(argv[:-1]):
        val = argv[i + 1]
        if arg in ("--body-file", "--input") or (arg == "-F" and "=" not in val):
            parts.append(_read(line, val) if val != "-" else "")
        elif arg in _FIELDS and "=@" in val:
            parts.append(_read(line, val.split("=@", 1)[1]))
    return "\n".join(parts)


# Git


def _git(seg: Segment) -> list[str] | None:
    argv = seg.argv
    if argv[0] != "git":
        return None
    i = 1
    while i < len(argv) and argv[i].startswith("-"):
        i += 2 if argv[i] in ("-C", "-c", "--git-dir", "--work-tree") else 1
    return argv[i:]


def check_push(line: Line, seg: Segment) -> str | None:
    args = _git(seg)
    if not args or args[0] != "push":
        return None
    for arg in args[1:]:
        forced = arg.startswith("--force") or (
            re.fullmatch(r"-[a-zA-Z]+", arg) is not None and "f" in arg
        )
        if forced or (arg.startswith("+") and len(arg) > 1):
            return (
                f"`{arg}` rewrites a pushed branch, and the repo forbids force pushes. "
                "Add new commits instead: merge the base in with `git merge "
                "origin/main` (or the parent branch), fix the conflicts, and run a "
                "plain `git push`."
            )
    return None


def check_stash(line: Line, seg: Segment) -> str | None:
    args = _git(seg)
    if not args or args[0] != "stash":
        return None
    sub = args[1] if len(args) > 1 else ""
    rest = args[2:] if not sub.startswith("-") else args[1:]
    if sub in ("list", "show", "drop"):
        return None
    message = any(
        a in ("-m", "--message")
        or a.startswith("--message=")
        or (re.fullmatch(r"-[a-zA-Z]+", a) is not None and "m" in a)
        for a in rest
    )
    if (sub == "push" or sub.startswith("-")) and message:
        return None
    if sub == "apply" and any(_SHA.match(a) or a.startswith("$") for a in rest):
        return None
    return (
        "The stash stack is shared by every worktree and session, so this can take "
        "another session's changes. Prefer a WIP commit. If you must stash: "
        "`git stash push -u -m <unique-tag>`, find its SHA with "
        "`git stash list --format='%H %gs'`, restore with `git stash apply <sha>` "
        "(never pop), then `git stash drop` the entry you found again by its tag."
    )


# Slots

_HEAVY_NODE = {"test", "build", "lint", "check-types", "typecheck", "vitest", "tsc"}
_HEAVY_NODE |= {"eslint", "turbo", "coverage"}
_QUIET = {"version", "--version", "-v", "help", "--help", "-h"}


def _slot_family(argv: list[str]) -> str | None:
    head, args = argv[0], argv[1:]
    if args and args[0] in _QUIET:
        return None
    if head == "go" and args and args[0] in ("test", "build", "vet"):
        return "go-slot"
    if head == "ginkgo" or (head == "golangci-lint" and args[:1] != ["fmt"]):
        return "go-slot"
    if head in ("vitest", "eslint", "tsc", "turbo"):
        return "node-slot"
    if head == "pnpm" and _HEAVY_NODE & set(args):
        return "node-slot"
    if head in ("bazel", "bazelisk") and args[:1] in (["build"], ["test"], ["run"]):
        return "bazel-slot"
    return None


def check_slots(line: Line, seg: Segment) -> str | None:
    slot = _slot_family(seg.argv)
    if slot is None or slot in seg.slots:
        return None
    import shutil  # Slow to import, and most commands never get here.

    if shutil.which(slot) is None:
        return None
    example = " ".join(seg.argv[:3])
    return (
        f"`{seg.argv[0]}` runs heavy builds that share this machine with other "
        f"agents. Prefix it with `{slot}`, as in `{slot} {example} ...`. Run only the "
        "tests for what you changed."
    )


# PR bodies


def _gh(seg: Segment) -> list[str] | None:
    argv = seg.argv
    if argv[0] != "gh":
        return None
    out: list[str] = []
    i = 1
    while i < len(argv):
        if argv[i] in ("-R", "--repo"):
            i += 2
            continue
        if not argv[i].startswith("--repo="):
            out.append(argv[i])
        i += 1
    return out


def _api(args: list[str]) -> tuple[str, str]:
    """Returns the method and path of a `gh api` call."""
    method = (_value(args, "-X", "--method") or "").upper()
    if not method:
        for a in args:
            if a.startswith("-X") and len(a) > 2:
                method = a[2:].upper()
    path = ""
    skip = {"-X", "--method", "-H", "--header", "-q", "--jq", "-t", "--template"}
    skip |= _FIELDS | {"--input", "--hostname", "--cache", "-p", "--preview"}
    i = 1
    while i < len(args):
        if args[i] in skip:
            i += 2
            continue
        if not args[i].startswith("-"):
            path = args[i]
            break
        i += 1
    if not method:
        fields = _FIELDS | {"--input"}
        method = "POST" if any(a in fields for a in args) else "GET"
    return method, path


def _current_body(line: Line, pr: str | None) -> str | None:
    import subprocess  # Only this rare check needs it: it is slow to import.

    cmd = ["gh", "pr", "view", *([pr] if pr else []), "--json", "body", "--jq", ".body"]
    try:
        out = subprocess.run(
            cmd, cwd=line.cwd, capture_output=True, text=True, timeout=15, check=True
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return out.stdout


def _fetches_body(seg: Segment) -> bool:
    args = _gh(seg) or [""]
    if args[:2] == ["pr", "view"]:
        return "body" in (_value(args, "--json") or "")
    return args[0] == "api" and ".body" in (_value(args, "-q", "--jq") or "")


def check_body(line: Line, seg: Segment) -> str | None:
    args = _gh(seg)
    if not args:
        return None
    pr: str | None = None
    if args[:2] == ["pr", "edit"]:
        flags = ("-b", "--body", "-F", "--body-file")
        if not any(
            a in flags or a.startswith(("--body=", "--body-file=")) for a in args
        ):
            return None
        pr = next((a for a in args[2:] if not a.startswith("-")), None)
    elif args[0] == "api":
        method, path = _api(args)
        m = re.search(r"pulls/(\d+)$", path)
        if not (m and method == "PATCH" and any(a.startswith("body=") for a in args)):
            return None
        pr = m[1]
    else:
        return None
    if SEDOSAUR_START in _texts(line, seg):
        return None
    if any(_fetches_body(s) for s in line.segments):
        return None
    current = _current_body(line, pr)
    if current is not None and SEDOSAUR_START not in current:
        return None
    return (
        "This replaces the PR body, and the new body has no Sedosaur block "
        f"(`{SEDOSAUR_START}` to `<!-- /sedosaur_comment -->`), so it would drop the "
        "review score. Fetch the body right before the edit with `gh pr view <n> "
        "--json body --jq .body > body.md`, change only the text outside the block, "
        "and run `gh pr edit <n> --body-file body.md`. Or change only the title. If a "
        "score is lost, ask a maintainer to run the Sedosaur restore."
    )


# Actions for a maintainer

_QUEUE = re.compile(r"dequeuePullRequest|enqueuePullRequest[\s\S]*\bjump\b")
_PROTECTION = re.compile(
    r"(create|update|delete)(BranchProtectionRule|RepositoryRuleset)"
)


def check_maintainer(line: Line, seg: Segment) -> str | None:
    args = _gh(seg)
    if not args:
        return None
    if args[:2] == ["pr", "review"] and ("--approve" in args or "-a" in args):
        return "Approving a PR is a maintainer's review."
    if args[:2] == ["pr", "merge"] and "--admin" in args:
        return "`gh pr merge --admin` skips the merge queue and branch protection."
    posts = args[:2] in (["pr", "comment"], ["issue", "comment"], ["pr", "review"])
    method, path = _api(args) if args[0] == "api" else ("GET", "")
    if (posts or method in _MUTATING) and re.search(
        r"@sedosaur\s+dismiss", _texts(line, seg), re.IGNORECASE
    ):
        return "`@sedosaur dismiss` overrules the review in a maintainer's name."
    if args[0] != "api":
        return None
    if path == "graphql":
        text = _texts(line, seg)
        if _QUEUE.search(text):
            return "Removing a PR from the merge queue or jumping it is a queue call."
        if _PROTECTION.search(text):
            return "This changes branch protection or a ruleset."
        return None
    if method not in _MUTATING:
        return None
    if "pending_deployments" in path:
        return "This approves or rejects a deployment gate."
    if "/rulesets" in path or re.search(r"/branches/[^/]+/protection", path):
        return "This changes branch protection or a ruleset."
    return None


def check_labels(line: Line) -> str | None:
    targets: set[str] = set()
    bulk = False
    for seg in line.segments:
        args = _gh(seg)
        if not args:
            continue
        if args[1:2] == ["edit"] and args[0] in ("pr", "issue"):
            if not any(a.startswith(("--add-label", "--remove-label")) for a in args):
                continue
            nums = [a for a in args[2:] if not a.startswith("-")][:1]
        elif args[0] == "api" and _api(args)[0] in _MUTATING:
            nums = re.findall(r"issues/(\S+?)/labels", _api(args)[1])
        else:
            continue
        targets.update(nums)
        bulk = bulk or (line.looped and any("$" in n for n in nums))
    if bulk or len(targets) > 3:
        return "This changes labels on more than 3 PRs or issues at once."
    return None


# Secrets


def _env_filtered(seg: Segment) -> bool:
    nxt = seg.next
    if nxt is None:
        return seg.captured or seg.redirected
    head, args = nxt.argv[0], nxt.argv[1:]
    if head in ("grep", "rg"):
        return not any(_SECRET_NAME.search(a.upper()) for a in args)
    if head == "wc":
        return True
    return head == "cut" and ("-f1" in args or _value(args, "-f") == "1")


def check_secrets(line: Line, seg: Segment) -> str | None:
    argv = seg.argv
    head, args = argv[0], argv[1:]
    safe = (
        "Use the value only inside a pipe or `$(...)`, such as `gh auth token | "
        "docker login --password-stdin` or `pbpaste | gh secret set NAME`, and never "
        "print or echo it."
    )
    if head in ("printenv", "env", "export", "set") and not [
        a for a in args if not a.startswith("-")
    ]:
        if head in ("export", "set") and not args and seg.printed:
            return f"`{head}` with no arguments prints every secret in the environment."
        if head in ("printenv", "env") and not _env_filtered(seg):
            return (
                f"`{head}` with no filter prints every secret in the environment. "
                f"Print one variable that is not a secret, or filter by name: `{head} "
                "| cut -d= -f1`."
            )
    if head == "printenv" and seg.printed and any(_SECRET_NAME.search(a) for a in args):
        return f"This prints a secret into the transcript. {safe}"
    if head in ("echo", "printf") and seg.printed:
        for a in args:
            for name in re.findall(r"\$\{?([A-Za-z_][A-Za-z0-9_]*)", a):
                if _SECRET_NAME.search(name.upper()):
                    return f"This prints `${name}` into the transcript. {safe}"
    if head in _READERS:
        quiet = head in ("grep", "rg") and any(
            re.fullmatch(r"-\w*[qclL]\w*", a) for a in args
        )
        files = [a for a in args if not a.startswith("-")]
        if head in ("grep", "rg", "awk", "sed"):
            files = files[1:]
        for a in files:
            name = os.path.basename(a)
            if name in _SAFE_ENV or _TEST_PATH.search(a):
                continue
            if not _KEY_FILES.search(a):
                continue
            if head == "sed" and any(x.startswith("-i") for x in args):
                continue
            if not quiet and seg.printed:
                return (
                    f"`{a}` holds secrets, and `{head}` prints them into the "
                    f"transcript. Read only the names you need, such as `grep -o "
                    f"'^[A-Z_]*=' {a}`. {safe}"
                )
    gh = _gh(seg) or []
    if gh[:2] == ["auth", "token"] and seg.printed:
        return f"`gh auth token` prints a live token. {safe}"
    if gh[:2] == ["auth", "status"] and "--show-token" in gh:
        return f"`--show-token` prints a live token. {safe}"
    if gh[:2] == ["secret", "set"]:
        body = _value(gh, "-b", "--body")
        if body is not None and "$" not in body:
            return (
                "Keep a secret value out of the command line: the transcript keeps "
                f"it. {safe}"
            )
    password = head == "security" and args[:1] in (
        ["find-generic-password"],
        ["find-internet-password"],
    )
    if password and ("-w" in args or "-g" in args) and seg.printed:
        return f"`security {args[0]} -w` prints the password. {safe}"
    return None


SEGMENT_DENY = (check_push, check_stash, check_slots, check_body, check_secrets)


def decide(command: str, cwd: Path) -> tuple[str, str] | None:
    """Returns the decision and its reason for a shell line, or None to let it run."""
    line = parse(command, cwd)
    deny = [r for s in line.segments for c in SEGMENT_DENY if (r := c(line, s))]
    if deny:
        return "deny", " ".join(dict.fromkeys(deny))
    ask = [r for s in line.segments if (r := check_maintainer(line, s))]
    if (labels := check_labels(line)) is not None:
        ask.append(labels)
    if ask:
        reason = " ".join(dict.fromkeys(ask))
        return "ask", f"{reason} Only a maintainer takes this action. Approve it?"
    return None


def main() -> None:
    try:
        data = json.load(sys.stdin)
        command = data.get("tool_input", {}).get("command") or ""
        result = decide(command, Path(data.get("cwd") or os.getcwd()))
    except Exception:  # A broken check must never block a developer.
        return
    if result is None:
        return
    decision, reason = result
    out = {
        "hookEventName": "PreToolUse",
        "permissionDecision": decision,
        "permissionDecisionReason": reason,
    }
    json.dump({"hookSpecificOutput": out}, sys.stdout)


if __name__ == "__main__":
    main()
