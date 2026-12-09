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
_HEREDOC = re.compile(r"(?<!<)<<(?!<)(-?)\s*(['\"]?)([A-Za-z_][\w-]*)\2")
# A shell with no `-c` and no script file runs a heredoc it reads as its script.
_SHELL = r"(bash|sh|zsh)(\s+-(?![a-zA-Z]*c)[a-zA-Z]+)*"
_SHELL_READS = re.compile(rf"(^|[\s;&|(/'\"]){_SHELL}\s*['\"]?\s*$")
_PIPES_TO_SHELL = re.compile(rf"^[^;&]*\|\s*(\S*/)?{_SHELL}\s*($|[;&|)])")
# A body set in the literal input, an `input[body]` field, or a JSON variable.
_INLINE_JSON = {"echo", "printf"}
_GQL_BODY = re.compile(
    r"updatePullRequest\s*\(\s*input\s*:\s*\{[^}]*\bbody\s*:"
    r"|input\[body\]=|\"body\"\s*:"
)
_GQL_ID = re.compile(
    r"pullRequestId\]?\\?\"?\s*[:=]\s*(?:\\?\"([^\"\\]+)\\?\"|\$(\w+)|(PR_[\w-]+))"
)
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


@dataclass(eq=False)
class Segment:
    """One simple command of a shell line, with how its standard output leaves."""

    argv: list[str]
    piped: bool = False
    captured: bool = False
    redirected: bool = False
    slots: set[str] = field(default_factory=set)
    next: "Segment | None" = None
    prev: "Segment | None" = None
    stdin: str | None = None
    heredoc: str | None = None
    cwd: Path = Path()


@dataclass
class Line:
    """A parsed shell line."""

    text: str
    cwd: Path
    segments: list[Segment] = field(default_factory=list)
    heredocs: list[str] = field(default_factory=list)
    fed: int = 0
    looped: bool = False
    dir: Path = Path()

    @property
    def variables(self) -> dict[str, str]:
        """The plain values the line assigns, first assignment first."""
        found: dict[str, str] = {}
        for m in _VARIABLE.finditer(self.text):
            found.setdefault(m[1], m[2].strip("'\""))
        return found


def _strip_heredocs(text: str, docs: list[str], scripts: list[str]) -> str:
    out: list[str] = []
    lines = text.split("\n")
    i = 0
    while i < len(lines):
        out.append(lines[i])
        line = lines[i]
        for m in _HEREDOC.finditer(line):
            body: list[str] = []
            i += 1
            while i < len(lines) and lines[i].strip() != m[3]:
                body.append(lines[i])
                i += 1
            docs.append("\n".join(body))
            before, after = line[: m.start()], line[m.end() :]
            if _SHELL_READS.search(before) or _PIPES_TO_SHELL.search(after):
                scripts.append(docs[-1])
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
    line = Line(text=text, cwd=cwd, dir=cwd)
    scripts: list[str] = []
    body = _strip_heredocs(text, line.heredocs, scripts).replace("\\\n", " ")
    _parse_into(line, body, set(), False)
    for script in scripts:
        _parse_into(line, script, set(), False)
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
                prev.next, seg.prev = seg, prev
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
            if tok == "<" and fd == "":
                seg.stdin = target
            if tok == "<<" and line.fed < len(line.heredocs):
                seg.heredoc = line.heredocs[line.fed]
                line.fed += 1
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
    seg.cwd = line.dir
    if argv[0] == "cd" and len(argv) > 1:
        line.dir = line.dir / Path(_expand(line, argv[1])).expanduser()
    line.segments.append(seg)
    return True


def _positionals(args: list[str], valued: set[str]) -> list[str]:
    """Returns the arguments that are not flags or the values of flags."""
    out: list[str] = []
    skip = False
    for arg in args:
        if skip:
            skip = False
        elif arg in valued:
            skip = True
        elif not arg.startswith("-"):
            out.append(arg)
    return out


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


def _read(line: Line, seg: Segment, path: str) -> str:
    try:
        p = Path(_expand(line, path)).expanduser()
        p = p if p.is_absolute() else seg.cwd / p
        return p.read_text()[:200_000] if p.stat().st_size < 200_000 else ""
    except (OSError, UnicodeDecodeError):
        return ""


def _texts(line: Line, seg: Segment) -> str:
    """Returns the text a gh command sends: inline values, heredocs, and files."""
    return "\n".join([line.text, *line.heredocs, _payload(line, seg)])


def _jq_positionals(args: list[str]) -> list[str]:
    """Returns the filter and the input files of a jq call."""
    takes = {"--arg": 2, "--argjson": 2, "--rawfile": 2, "--slurpfile": 2}
    takes |= {"-f": 1, "--from-file": 1, "--indent": 1, "-L": 1}
    out: list[str] = []
    i = 0
    while i < len(args):
        if args[i] in takes:
            i += takes[args[i]] + 1
            continue
        if not args[i].startswith("-") or args[i] == "-":
            out.append(args[i])
        i += 1
    return out


def _jq_null(seg: Segment) -> bool:
    return seg.argv[0] == "jq" and any(
        a in ("-n", "--null-input") or re.fullmatch(r"-[a-zA-Z]*n[a-zA-Z]*", a)
        for a in seg.argv[1:]
    )


def _payload(line: Line, seg: Segment) -> str:
    """Returns what a gh command reads: its heredoc, files, and the files or heredoc
    of a `cat` or `jq` that pipes into it."""
    parts = [seg.heredoc or ""]
    argv = seg.argv
    files: list[str] = []
    for i, arg in enumerate(argv):
        val = argv[i + 1] if i + 1 < len(argv) else ""
        if arg.startswith(("--body-file=", "--input=")):
            files.append(arg.split("=", 1)[1])
        elif arg in ("--body-file", "--input") or (arg == "-F" and "=" not in val):
            files.append(val)
        elif arg in _FIELDS and "=@" in val:
            files.append(val.split("=@", 1)[1])
    for path in files:
        if path != "-":
            parts.append(_read(line, seg, path))
        elif seg.stdin:
            parts.append(_read(line, seg, seg.stdin))
        elif seg.prev is not None and seg.prev.argv[0] == "cat":
            prev = seg.prev
            names = [a for a in prev.argv[1:] if not a.startswith("-")]
            parts.extend(_read(line, prev, f) for f in names)
            parts.append(prev.heredoc or "")
        elif seg.prev is not None and seg.prev.argv[0] == "jq":
            # jq changes its input: only the identity filter sends it as it is.
            prev = seg.prev
            names = _jq_positionals(prev.argv[1:])
            if names[:1] == ["."] and not _jq_null(prev):
                parts.extend(_read(line, prev, f) for f in names[1:])
                parts.append(prev.heredoc or "")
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
    if sub in ("list", "show") or (sub == "drop" and rest):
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
        "(never pop), then find the entry again by its tag and run "
        "`git stash drop stash@{n}` with its current index."
    )


# Slots

_HEAVY_NODE = {"test", "build", "lint", "check-types", "typecheck", "vitest", "tsc"}
_HEAVY_NODE |= {"eslint", "turbo", "coverage"}
_QUIET = {"version", "--version", "-v", "help", "--help", "-h"}


def _pnpm_script(args: list[str]) -> str:
    """Returns the script or binary a pnpm call runs, or its command."""
    pos = _positionals(args, {"-F", "--filter", "-C", "--dir", "--package"})
    while pos and pos[0] in ("exec", "run", "dlx"):
        pos = pos[1:]
    return pos[0] if pos else ""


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
    if head == "pnpm" and _pnpm_script(args).split(":")[0] in _HEAVY_NODE:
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


def _repo(seg: Segment) -> str | None:
    return _value(seg.argv, "-R", "--repo")


_EDIT_VALUED = {"-t", "--title", "-b", "--body", "-F", "--body-file", "-B", "--base"}
_EDIT_VALUED |= {"-m", "--milestone", "--add-label", "--remove-label"}
_EDIT_VALUED |= {"--add-assignee", "--remove-assignee", "--add-reviewer"}
_EDIT_VALUED |= {"--remove-reviewer", "--add-project", "--remove-project"}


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


def _current_body(seg: Segment, args: list[str]) -> str | None:
    """Returns the output of a gh call that prints a PR body, or None if it fails."""
    import subprocess  # Only this rare check needs it: it is slow to import.

    cmd = ["gh", *args]
    try:
        out = subprocess.run(
            cmd, cwd=seg.cwd, capture_output=True, text=True, timeout=15, check=True
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return out.stdout


def _fetches_body(seg: Segment) -> bool:
    args = _gh(seg) or [""]
    if args[:2] == ["pr", "view"]:
        return "body" in (_value(args, "--json") or "")
    return args[0] == "api" and ".body" in (_value(args, "-q", "--jq") or "")


def _node_lookup(line: Line, seg: Segment, sent: str) -> list[str]:
    """Returns the gh call that prints the body of the PR a mutation names."""
    m = _GQL_ID.search(sent)
    node = m and (
        m[1]
        or m[3]
        or next(
            (a.split("=", 1)[1] for a in seg.argv if a.startswith(f"{m[2]}=")), None
        )
    )
    if not node or "$" in node:
        # The ID is computed: check the PR that a `gh pr view N --json id` in the
        # line names, or else the PR of the current branch.
        lookup = ["pr", "view", "--json", "body", "--jq", ".body"]
        for other in line.segments:
            args = _gh(other) or []
            if args[:2] == ["pr", "view"] and "id" in (_value(args, "--json") or ""):
                pr = _positionals(args[2:], {"--json", "-q", "--jq", "-t"})[:1]
                repo = _repo(other)
                lookup = ["pr", "view", *pr, "--json", "body", "--jq", ".body"]
                lookup += ["--repo", repo] if repo else []
        return lookup
    query = f'query={{node(id:"{node}"){{... on PullRequest{{body}}}}}}'
    return ["api", "graphql", "-f", query, "--jq", ".data.node.body"]


def check_body(line: Line, seg: Segment) -> str | None:
    args = _gh(seg)
    if not args:
        return None
    lookup: list[str] | None
    if args[:2] == ["pr", "edit"]:
        flags = ("-b", "--body", "-F", "--body-file")
        if not any(
            a in flags or a.startswith(("--body=", "--body-file=")) for a in args
        ):
            return None
        pr = _positionals(args[2:], _EDIT_VALUED)[:1]
        repo = _repo(seg)
        lookup = ["pr", "view", *pr, "--json", "body", "--jq", ".body"]
        lookup += ["--repo", repo] if repo else []
    elif args[0] == "api":
        method, path = _api(args)
        sent = f"{' '.join(seg.argv)}\n{_payload(line, seg)}"
        if path == "graphql":
            # Another command in the line, such as a script heredoc, may build the
            # mutation.
            sent = _texts(line, seg)
            if "updatePullRequest" not in sent or not _GQL_BODY.search(sent):
                return None
            lookup = _node_lookup(line, seg, sent)
        else:
            m = re.search(r"repos/(.+)/(?:pulls|issues)/(\d+)$", _expand(line, path))
            inputs = any(a.startswith("--input") for a in args)
            payload = _payload(line, seg)
            # A file or a script output the hook cannot read may hold a body. Only
            # JSON that echo, printf, or `jq -n` builds in the line shows in its text.
            prev = seg.prev
            inline = (
                _value(args, "--input") == "-"
                and seg.stdin is None
                and (prev is None or prev.argv[0] in _INLINE_JSON or _jq_null(prev))
            )
            unread = not payload.strip() and (not inline or "body" in line.text)
            sends = any(a.startswith("body=") for a in args) or (
                inputs and (unread or '"body"' in payload)
            )
            if not (m and method == "PATCH" and sends):
                return None
            repo = m[1] if re.fullmatch(r"[\w.-]+/[\w.-]+", m[1]) else _repo(seg)
            lookup = ["pr", "view", m[2], "--json", "body", "--jq", ".body"]
            lookup += ["--repo", repo] if repo else []
    else:
        return None
    if SEDOSAUR_START in _texts(line, seg):
        return None
    before = line.segments[: next(i for i, s in enumerate(line.segments) if s is seg)]
    if any(_fetches_body(s) and not _leaks(s) for s in before):
        return None
    current = _current_body(seg, lookup) if lookup else None
    if current is None or SEDOSAUR_START not in current:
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

_APPROVE = re.compile(r"(add|submit)PullRequestReview[\s\S]*APPROVE")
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
        if _APPROVE.search(text):
            return "Approving a PR is a maintainer's review."
        if "dismissPullRequestReview" in text:
            return "This dismisses a review."
        if "mergePullRequest" in text:
            return "This merges a PR outside the merge queue."
        if _QUEUE.search(text):
            return "Removing a PR from the merge queue or jumping it is a queue call."
        if _PROTECTION.search(text):
            return "This changes branch protection or a ruleset."
        return None
    if method not in _MUTATING:
        return None
    if re.search(r"pulls/\d+/reviews$", path) and "event=APPROVE" in args:
        return "Approving a PR is a maintainer's review."
    if re.search(r"pulls/\d+/reviews/\d+/dismissals$", path):
        return "This dismisses a review."
    if re.search(r"pulls/\d+/merge$", path):
        return "This merges a PR outside the merge queue."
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
            nums = _positionals(args[2:], _EDIT_VALUED)
            nums = nums if args[0] == "issue" else nums[:1]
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


_PASS = {"cat", "head", "tail", "grep", "rg", "sed", "awk", "sort", "uniq", "tee"}
_PASS |= {"less", "more", "tr", "column", "nl", "base64", "xxd", "od", "strings"}


def _hides(seg: Segment) -> bool:
    """The command drops the values it reads and keeps at most the names."""
    head, args = seg.argv[0], seg.argv[1:]
    if head == "wc":
        return True
    if head == "cut":
        return "-f1" in args or _value(args, "-f") == "1"
    if head == "sed":
        return any(re.fullmatch(r"s(.)=\.\*\1[^&\\]*\1g?", a) for a in args)
    return head in ("grep", "rg") and any(
        re.fullmatch(r"-\w*[qclL]\w*", a) for a in args
    )


def _leaks(seg: Segment) -> bool:
    """The standard output of the segment reaches the transcript."""
    cur = seg
    while cur.piped:
        nxt = cur.next
        if nxt is None or _hides(nxt) or nxt.argv[0] not in _PASS:
            return False
        cur = nxt
    return not (cur.captured or cur.redirected)


def _env_grep_safe(seg: Segment) -> bool:
    """`env | grep PATTERN` matches no line of a secret in this environment. The hook
    runs in the same environment as the agent's shell."""
    nxt = seg.next
    if nxt is None or nxt.argv[0] != "grep" or nxt.next is not None:
        return False
    flags = "".join(a[1:] for a in nxt.argv[1:] if re.fullmatch(r"-[a-zA-Z]+", a))
    pos = [a for a in nxt.argv[1:] if not a.startswith("-")]
    if "v" in flags or len(pos) != 1:
        return False
    pattern = pos[0] if "E" in flags else pos[0].replace("\\|", "|")
    try:
        found = re.compile(pattern, re.IGNORECASE if "i" in flags else 0)
    except re.error:
        return False
    return not any(
        found.search(f"{k}={v}") and _SECRET_NAME.search(k.upper())
        for k, v in os.environ.items()
    )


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
        if head in ("export", "set") and not args and _leaks(seg):
            return f"`{head}` with no arguments prints every secret in the environment."
        if head in ("printenv", "env") and _leaks(seg) and not _env_grep_safe(seg):
            return (
                f"`{head}` prints every secret in the environment, and a filter such "
                "as grep prints whole `NAME=value` lines. Print one variable that is "
                f"not a secret with `printenv NAME`, or list names: `{head} | cut "
                "-d= -f1`."
            )
    if head == "printenv" and _leaks(seg) and any(_SECRET_NAME.search(a) for a in args):
        return f"This prints a secret into the transcript. {safe}"
    if head in ("echo", "printf") and _leaks(seg):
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
            if not quiet and _leaks(seg):
                return (
                    f"`{a}` holds secrets, and `{head}` prints them into the "
                    "transcript. Read only the names you need, such as `cut -d= -f1 "
                    f"{a}`. {safe}"
                )
    gh = _gh(seg) or []
    if gh[:2] == ["auth", "token"] and _leaks(seg):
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
    if password and ("-w" in args or "-g" in args) and _leaks(seg):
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
