#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import re
import subprocess
import sys
import tempfile
from collections.abc import Callable, Set
from dataclasses import dataclass, replace
from itertools import pairwise
from pathlib import Path
from typing import Any

from review import render
from review.findings import Dismissal, Finding, Review, parse

GH = Callable[..., str]
"""Runs `gh` with the given arguments and optional stdin, and returns its stdout."""
Authority = Callable[[dict[str, Any]], bool]
"""Reports whether the author of a comment can dismiss a finding."""

THREADS = """query($o: String!, $r: String!, $p: Int!, $endCursor: String) {
  repository(owner: $o, name: $r) {
    pullRequest(number: $p) {
      reviewThreads(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          isResolved
          path
          comments(first: 100) {
            nodes { databaseId author { __typename login } body }
          }
        }
      }
    }
  }
}"""
EDITS = """query($o: String!, $r: String!, $p: Int!, $endCursor: String) {
  repository(owner: $o, name: $r) {
    pullRequest(number: $p) {
      userContentEdits(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes { editor { __typename login } diff editedAt }
      }
    }
  }
}"""
REPLY = """mutation($t: ID!, $b: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $t, body: $b}) {
    comment { id }
  }
}"""
BLOB = """query($o: String!, $r: String!, $e: String!) {
  repository(owner: $o, name: $r) { object(expression: $e) { oid } }
}"""
RESOLVE = """mutation($t: ID!) {
  resolveReviewThread(input: {threadId: $t}) { thread { id } }
}"""
THREAD_NODES = (
    ".data.repository.pullRequest.reviewThreads.nodes[]"
    " | {id, path, resolved: .isResolved, comments: .comments.nodes} | tojson"
)


COMMAND = re.compile(r"@sedosaur\s+dismiss\b", re.IGNORECASE)
"""The reply on the thread of a finding that dismisses it."""
WRITE = {"admin", "write"}
"""The repository permissions that can dismiss a finding. GitHub reports maintain as
write."""
AGENTS = frozenset({"synnax-claude-code", "synnax-codex"})
"""The logins of the agents whose rebuttals the bot judges."""
DISMISSED = "Every finding of the review is dismissed or withdrawn."
SETTLED = "The review of {head} finds this fixed: {reason}"
DROPPED = "The pull request no longer holds this commit. Review its new head."
ANSWER_START = "<!-- sedosaur_answer "
ANSWER_END = " -->"
# The REST fields of a comment, in the shape that GraphQL serves.
_FIXED = re.compile(r"(?:\*agent reply\.\*\s*)?fixed (?:in|by)\b", re.IGNORECASE)
_COMMENT = (
    "{id, login: .user.login, author: {__typename: .user.type, login: (.user.login | "
    'rtrimstr("[bot]"))}, body}'
)
_MENTION = re.compile(r"@sedosaur\b", re.IGNORECASE)

_SUMMARY = re.compile(
    f"{re.escape(render.SUMMARY_START)}.*?{re.escape(render.SUMMARY_END)}", re.DOTALL
)


_GH_API = Path(__file__).resolve().parents[1] / "gh_api.sh"
_REPEATABLE = {"GET", "PATCH", "PUT"}
_FIELDS = {"-f", "-F", "--field", "--raw-field", "--input"}


def json_lines(out: str) -> list[Any]:
    """Parses one JSON value per line of `gh --jq` output. It splits only on newlines,
    since `str.splitlines` also splits on U+2028 and U+2029, which jq leaves raw inside
    strings."""
    return [json.loads(line) for line in out.split("\n") if line]


def gh(*args: str, stdin: str | None = None, env: dict[str, str] | None = None) -> str:
    """Runs `gh` with the given arguments and returns its stdout. A read, a GraphQL
    query, a PATCH, or a PUT retries a transient failure as `gh_api.sh` does. Any other
    call runs once: a failed call can still land, so a retry could post twice."""
    if not _repeatable(args):
        return _run(["gh", *args], stdin=stdin, env=env)
    with tempfile.NamedTemporaryFile("w") as body:
        body.write(stdin or "")
        body.flush()
        # Each attempt reads the body again, and stdin is empty after the first.
        rest = [
            body.name if (prev, a) == ("--input", "-") else a
            for prev, a in pairwise(args)
        ]
        return _run([str(_GH_API), *rest], stdin=None, env=env)


def _run(cmd: list[str], *, stdin: str | None, env: dict[str, str] | None) -> str:
    try:
        return subprocess.run(
            cmd, input=stdin, stdout=subprocess.PIPE, text=True, check=True, env=env
        ).stdout
    except subprocess.CalledProcessError as e:
        # gh prints the body of a failed call, which says why, to stdout.
        print(e.stdout, file=sys.stderr)
        raise


def _repeatable(args: tuple[str, ...]) -> bool:
    if args[:1] != ("api",):
        return False
    if "graphql" in args:
        return any(a.startswith("query=query") for a in args)
    method = next((b for a, b in pairwise(args) if a in ("-X", "--method")), None)
    if method is None:
        # gh sends a call with fields as a POST.
        return not _FIELDS.intersection(args)
    return method.upper() in _REPEATABLE


@dataclass(frozen=True, kw_only=True)
class Target:
    """The pull request and commits a review covers."""

    repo: str
    pr: int
    head: str
    base: str
    check_run: int | None
    """The check run that the review completes, or None for a replay, which posts
    nothing."""
    run_url: str
    bot: str
    """The slug of the GitHub App the review posts as."""


def post(rec: dict[str, Any], *, target: Target, gh: GH) -> None:
    """Posts the review of a record, without the findings that someone with write access
    dismissed or that the bot withdrew. A review with no finding left scores 5, and so
    does the head when the rest are dismissed or withdrawn while the review posts.
    Findings on lines of the diff become one review of inline threads, and other
    findings on a file of the diff become file threads, skipping any finding an
    unresolved thread of the bot already holds. Such a thread gets the finding's new
    heading when its severity changed, and keeps the rest of its comment. The findings
    on other files go in one comment the bot edits on each review. The check run takes
    its output before any other write. Then the summary in the pull request body is
    replaced and the check run completes. Last, while the target is still the head of
    the pull request, each open thread of the bot whose finding the review marks fixed,
    and does not report, is resolved with the reason as a reply. A failure there only
    warns. When a force push dropped the target from the pull request, GitHub takes no
    thread on it, so the check run completes as neutral and nothing else is written.
    """
    t = target
    # One read gives the head and the base. The base is the one GitHub checks threads
    # against, and a later change of it starts a new review.
    head, base = gh(
        "api", f"repos/{t.repo}/pulls/{t.pr}", "--jq", ".head.sha, .base.ref"
    ).split()
    if _dropped(t, gh, head):
        print(f"::notice::A force push dropped {t.head}, so its review is not posted.")
        output = {"title": "A force push dropped this commit", "summary": DROPPED}
        done = {"status": "completed", "conclusion": "neutral", "output": output}
        write(gh, "PATCH", f"repos/{t.repo}/check-runs/{t.check_run}", done)
        return
    review = parse(rec["review"])
    found = threads(t, gh)
    can = authority(t, gh)
    # Only the bot writes the comment of outside findings, and the writes below touch no
    # other comment, so one read serves both.
    said = comments(t, gh)
    gone = {(d.path, d.title) for d in dismissals(t, gh, found, can, said=said)}
    reported = {(f.path, render.title(render.heading(f))) for f in review.findings}
    review = _drop(review, gone)
    run = f"repos/{t.repo}/check-runs/{t.check_run}"
    output = render.check(review)
    # The summary links the check run, so its output lands first.
    write(gh, "PATCH", run, {"output": output})
    blob = f"https://github.com/{t.repo}/blob/{t.head}"
    diff = _diff_lines(t, gh, base)
    # GitHub threads only the files of the diff. A finding on another file goes in the
    # outside comment, which takes no rebuttal.
    threaded = [f for f in review.findings if f.path in diff]
    posted = {(th.path, th.title): th for th in found if not th.resolved}
    fresh = [f for f in threaded if (f.path, f.title) not in posted]
    inline = [f for f in fresh if set(f.lines) <= diff[f.path]]
    for f in threaded:
        th = posted.get((f.path, f.title))
        if th is not None and th.heading != render.heading(f):
            body = render.heading(f) + th.body[len(th.heading) :]
            comment = f"repos/{t.repo}/pulls/comments/{th.comment}"
            write(gh, "PATCH", comment, {"body": body})
    if inline:
        anchored = [_anchor(f) | {"body": render.comment(f, blob=blob)} for f in inline]
        payload = {
            "commit_id": t.head,
            "event": "COMMENT",
            "body": "",
            "comments": anchored,
        }
        write(gh, "POST", f"repos/{t.repo}/pulls/{t.pr}/reviews", payload)
    for f in (f for f in fresh if f not in inline):
        payload = {
            "commit_id": t.head,
            "path": f.path,
            "subject_type": "file",
            "body": render.comment(f, blob=blob, located=True),
        }
        write(gh, "POST", f"repos/{t.repo}/pulls/{t.pr}/comments", payload)
    outside = [f for f in review.findings if f not in threaded]
    _upsert_outside(
        t, gh, render.outside(outside, blob=blob), created=bool(outside), said=said
    )
    message = gh("api", f"repos/{t.repo}/commits/{t.head}", "--jq", ".commit.message")
    body = gh("api", f"repos/{t.repo}/pulls/{t.pr}", "--jq", '.body // ""')
    block = render.summary(
        review,
        count=render.reviews(body) + 1,
        commit=f"https://github.com/{t.repo}/commit/{t.head}",
        message=message,
        run_url=t.run_url,
        blob=blob,
    )
    body = render.splice(body.removesuffix("\n"), block)
    write(gh, "PATCH", f"repos/{t.repo}/pulls/{t.pr}", {"body": body})
    # A write without the output clears its text, which the skip, the carry, and a
    # rescore read.
    done = {"status": "completed", "conclusion": "success", "output": output}
    write(gh, "PATCH", run, done)
    try:
        fixed = {
            (f.path, f.title): f.reason
            for f in review.fixed
            if (f.path, f.title) not in reported | gone
        }
        _settle(t, gh, found, fixed)
    except subprocess.CalledProcessError as e:
        print(f"::warning::Could not resolve settled threads: {e}", file=sys.stderr)
    if review.findings:
        recheck(t, gh, can)


def _dropped(t: Target, gh: GH, head: str) -> bool:
    if head == t.head:
        return False
    compare = f"repos/{t.repo}/compare/{t.head}...{head}"
    return gh("api", compare, "--jq", ".status").strip() not in ("ahead", "identical")


def _drop(review: Review, gone: set[tuple[str, str]]) -> Review:
    kept = [f for f in review.findings if (f.path, f.title) not in gone]
    if len(kept) == len(review.findings):
        return review
    if kept:
        return replace(review, findings=kept)
    return replace(review, score=5, verdict=DISMISSED, findings=kept)


def _commentable(patch: str) -> set[int]:
    """Returns the lines of the new file that a review comment can anchor to."""
    lines: set[int] = set()
    n = 0
    # `str.splitlines` also splits inside a line, as at a form feed.
    for row in patch.split("\n"):
        if m := re.match(r"@@ -\d+(?:,\d+)? \+(\d+)", row):
            n = int(m[1])
        elif row.startswith(("+", " ")):
            lines.add(n)
            n += 1
    return lines


def write(gh: GH, method: str, path: str, payload: dict[str, Any]) -> None:
    gh("api", "-X", method, path, "--input", "-", stdin=json.dumps(payload))


def _diff_lines(t: Target, gh: GH, ref: str) -> dict[str, set[int]]:
    # GitHub checks a thread against the base branch as it is now. The base commit of
    # the review lags it after a push to the base branch.
    out = gh(
        "api",
        f"repos/{t.repo}/compare/{ref}...{t.head}",
        "--jq",
        ".files[] | {filename, patch} | tojson",
    )
    files = json_lines(out)
    return {f["filename"]: _commentable(f["patch"] or "") for f in files}


@dataclass(frozen=True, kw_only=True)
class Thread:
    """A review thread that a finding of the bot started."""

    id: str
    path: str
    title: str
    body: str
    """The finding's comment."""
    comment: int
    """The database ID of the finding's comment."""
    resolved: bool
    replies: list[dict[str, Any]]
    """The comments after the finding, oldest first, as GraphQL serves them."""

    @property
    def heading(self) -> str:
        """The first line of the finding's comment."""
        return self.body.split("\n", 1)[0]


def threads(t: Target, gh: GH) -> list[Thread]:
    """Returns each review thread that a finding of the bot started."""
    owner, name = t.repo.split("/")
    out = gh(
        "api",
        "graphql",
        "--paginate",
        "-f",
        f"query={THREADS}",
        "-f",
        f"o={owner}",
        "-f",
        f"r={name}",
        "-F",
        f"p={t.pr}",
        "--jq",
        THREAD_NODES,
    )
    found: list[Thread] = []
    for node in json_lines(out):
        if not node["comments"]:
            continue
        first, *replies = node["comments"]
        if not by_bot(t, first):
            continue
        if title := render.title(first["body"]):
            found.append(
                Thread(
                    id=node["id"],
                    path=node["path"],
                    title=title,
                    body=first["body"],
                    comment=first["databaseId"],
                    resolved=node["resolved"],
                    replies=replies,
                )
            )
    return found


def _settle(
    t: Target, gh: GH, found: list[Thread], fixed: dict[tuple[str, str], str]
) -> None:
    done = [th for th in found if not th.resolved and (th.path, th.title) in fixed]
    if not done:
        return
    pr = f"repos/{t.repo}/pulls/{t.pr}"
    if gh("api", pr, "--jq", ".head.sha").strip() != t.head:
        return
    for th in done:
        resolve(gh, th)
        reason = fixed[(th.path, th.title)]
        reply(gh, th, SETTLED.format(head=t.head, reason=reason))


def reply(gh: GH, thread: Thread, body: str) -> None:
    gh(
        "api",
        "graphql",
        "-f",
        f"query={REPLY}",
        "-f",
        f"t={thread.id}",
        "-f",
        f"b={body}",
    )


def resolve(gh: GH, thread: Thread) -> None:
    gh("api", "graphql", "-f", f"query={RESOLVE}", "-f", f"t={thread.id}")


def dismissed(found: list[Thread], can: Authority) -> list[Dismissal]:
    """Returns each finding that someone with write access dismissed in one of the
    threads."""
    out: list[Dismissal] = []
    for th in found:
        reasons = (command(c["body"]) for c in th.replies if can(c))
        reason = next((r for r in reasons if r is not None), None)
        if reason is not None:
            out.append(Dismissal(path=th.path, title=th.title, reason=reason))
    return out


def withdrawn(t: Target, gh: GH, found: list[Thread]) -> list[Dismissal]:
    """Returns each finding that the bot withdrew on its thread in the threads after a
    rebuttal, while the finding's file at the head is the file the bot judged."""
    out: list[Dismissal] = []
    for th in found:
        records = [
            _record(c["body"])
            for c in th.replies
            if by_bot(t, c) and c["body"].startswith(ANSWER_START)
        ]
        records = [r for r in records if r.get("withdrawn")]
        if records and records[-1]["blob"] == blob(t, gh, t.head, th.path):
            reason = records[-1]["reason"]
            out.append(
                Dismissal(path=th.path, title=th.title, reason=reason, withdrawn=True)
            )
    return out


def dismissals(
    t: Target,
    gh: GH,
    found: list[Thread],
    can: Authority,
    *,
    said: list[dict[str, Any]] | None = None,
) -> list[Dismissal]:
    """Returns each finding that someone with write access dismissed, on its thread in
    the threads or by its title in a record of the bot, and each finding that the bot
    withdrew and that still holds.

    :param said: The comments on the pull request, when the caller has read them.
    """
    said = comments(t, gh) if said is None else said
    bound = [a for a in answers(t, said) if "path" in a]
    return (
        dismissed(found, can)
        + [
            Dismissal(path=a["path"], title=a["title"], reason=a["reason"])
            for a in bound
        ]
        + withdrawn(t, gh, found)
    )


def answers(t: Target, found: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Returns the record in each of the bot's answers to a dismissal, from the comments
    on the pull request. A record of a dismissal holds the `path`, `title`, and `reason`
    of its finding."""
    return [
        _record(c["body"])
        for c in found
        if c["login"] == f"{t.bot}[bot]" and c["body"].startswith(ANSWER_START)
    ]


def _record(body: str) -> dict[str, Any]:
    data: dict[str, Any] = json.loads(body[len(ANSWER_START) :].split(ANSWER_END)[0])
    return data


def _is_bot(author: dict[str, Any] | None, logins: Set[str]) -> bool:
    # GraphQL gives a bot's login without its [bot] suffix, so a person can have the
    # same login.
    return (
        author is not None
        and author["__typename"] == "Bot"
        and author["login"] in logins
    )


def by_bot(t: Target, comment: dict[str, Any]) -> bool:
    """Reports whether the bot wrote a comment in the shape that GraphQL serves."""
    return _is_bot(comment["author"], {t.bot})


def pending(t: Target, th: Thread) -> list[dict[str, Any]]:
    """Returns the replies of a thread after the last reply of the bot."""
    last = max((i for i, r in enumerate(th.replies) if by_bot(t, r)), default=-1)
    return th.replies[last + 1 :]


def rebutted(t: Target, th: Thread, can: Authority) -> bool:
    """Reports whether an open thread waits for the bot to judge a rebuttal: a reply
    after the bot's last verdict, from someone with write access or an agent, that is
    not a note of a fix. A dismiss command of someone with write access among those
    replies takes precedence."""
    last = max((i for i, r in enumerate(th.replies) if ruling(t, r)), default=-1)
    replies = th.replies[last + 1 :]
    if th.resolved or any(command(r["body"]) is not None and can(r) for r in replies):
        return False
    return any(
        trusted(r, can) and not _FIXED.match(_unquoted(r["body"]).strip())
        for r in replies
    )


def ruling(t: Target, comment: dict[str, Any]) -> bool:
    """Reports whether a comment is the bot's verdict on a rebuttal, a hold or a
    withdrawal, from the record in it."""
    if not by_bot(t, comment) or not comment["body"].startswith(ANSWER_START):
        return False
    record = _record(comment["body"])
    return bool(record.get("held") or record.get("withdrawn"))


def trusted(comment: dict[str, Any], can: Authority) -> bool:
    """Reports whether someone with write access or an agent wrote a comment, so the
    bot judges it as a rebuttal."""
    return can(comment) or _is_bot(comment["author"], AGENTS)


def blob(t: Target, gh: GH, commit: str, path: str) -> str | None:
    """Returns the ID of the blob of a file at a commit, or None when it has none."""
    owner, name = t.repo.split("/")
    out = gh(
        "api",
        "graphql",
        "-f",
        f"query={BLOB}",
        "-f",
        f"o={owner}",
        "-f",
        f"r={name}",
        "-f",
        f"e={commit}:{path}",
        "--jq",
        ".data.repository.object.oid",
    ).strip()
    return None if out in ("", "null") else out


def answer(record: dict[str, Any], text: str) -> str:
    """Renders a comment of the bot that holds a record `answers` reads."""
    # A ">" in a field would end the HTML comment early.
    data = json.dumps(record).replace(">", "\\u003e")
    return f"{ANSWER_START}{data}{ANSWER_END}\n\n{text}"


def command(body: str) -> str | None:
    """Returns the text of a reply beside the dismiss command, or None when the reply
    holds no command. Quoted lines do not count."""
    text = _unquoted(body)
    if not COMMAND.search(text):
        return None
    return COMMAND.sub("", text).strip().lstrip(",:;").strip()


def _unquoted(body: str) -> str:
    return "\n".join(r for r in body.splitlines() if not r.lstrip().startswith(">"))


def authority(t: Target, gh: GH) -> Authority:
    """Returns an `Authority` that accepts a person with write access to the repository,
    and never a bot. It asks GitHub once for each login."""
    known: dict[str, bool] = {}

    def can(comment: dict[str, Any]) -> bool:
        author = comment["author"]
        if author is None or author["__typename"] != "User":
            return False
        login = author["login"]
        if login not in known:
            path = f"repos/{t.repo}/collaborators/{login}/permission"
            known[login] = gh("api", path, "--jq", ".permission").strip() in WRITE
        return known[login]

    return can


def newest(t: Target, gh: GH, commit: str, key: str) -> dict[str, Any] | None:
    """Returns the newest check run of the bot's reviews of a commit for a key, or None.

    :param key: The external ID of the review's check run, `<pr>:<base ref>`.
    """
    out = gh(
        "api",
        f"repos/{t.repo}/commits/{commit}/check-runs"
        "?check_name=Sedosaur%20Review&filter=all&per_page=100",
        "--jq",
        ".check_runs[] | tojson",
    )
    runs = json_lines(out)
    ours = [r for r in runs if r["app"]["slug"] == t.bot and r["external_id"] == key]
    return max(ours, key=lambda r: r["started_at"], default=None)


def current(run: dict[str, Any]) -> bool:
    """Reports whether a check run of the bot holds a review under the current rules.
    A review under older rules can score 5 with findings open."""
    return render.RULES in (run["output"]["text"] or "")


def reviewed(t: Target, gh: GH) -> list[str]:
    """Returns each commit that the bot reviewed, newest first, from the revisions of
    the pull request body."""
    commits: list[str] = []
    for block in summaries(t, gh):
        found = re.findall(r"/commit/([0-9a-f]{40})", block)
        if found and found[-1] not in commits:
            commits.append(found[-1])
    return commits


def summaries(t: Target, gh: GH) -> list[str]:
    """Returns each summary that the bot wrote in the pull request body, newest first,
    from the revisions of the body."""
    owner, name = t.repo.split("/")
    out = gh(
        "api",
        "graphql",
        "--paginate",
        "-f",
        f"query={EDITS}",
        "-f",
        f"o={owner}",
        "-f",
        f"r={name}",
        "-F",
        f"p={t.pr}",
        "--jq",
        ".data.repository.pullRequest.userContentEdits.nodes[] | tojson",
    )
    blocks: list[str] = []
    for e in json_lines(out):
        block = _SUMMARY.search(e["diff"] or "")
        if _is_bot(e["editor"], {t.bot}) and block is not None:
            blocks.append(block[0])
    return blocks


def _anchor(f: Finding) -> dict[str, Any]:
    anchor: dict[str, Any] = {"path": f.path, "line": f.line, "side": "RIGHT"}
    if f.start_line is not None and f.start_line < f.line:
        anchor |= {"start_line": f.start_line, "start_side": "RIGHT"}
    return anchor


def outside_findings(
    t: Target, gh: GH, *, said: list[dict[str, Any]] | None = None
) -> set[tuple[str, str]]:
    """Returns the path and title of each finding that the bot's comment of findings
    outside the diff lists.

    :param said: The comments on the pull request, when the caller has read them.
    """
    c = _outside(t, gh, said)
    return set() if c is None else render.outside_listed(c["body"])


def comments(t: Target, gh: GH) -> list[dict[str, Any]]:
    """Returns the comments on the pull request in the shape that GraphQL serves."""
    out = gh(
        "api",
        "--paginate",
        f"repos/{t.repo}/issues/{t.pr}/comments",
        "--jq",
        f".[] | {_COMMENT} | tojson",
    )
    return json_lines(out)


def replies(
    t: Target, gh: GH, can: Authority, *, said: list[dict[str, Any]] | None = None
) -> list[dict[str, Any]]:
    """Returns each comment on the pull request that mentions the bot outside a quote,
    from someone with write access or an agent, oldest first.

    :param said: The comments on the pull request, when the caller has read them.
    """
    return [
        c
        for c in (comments(t, gh) if said is None else said)
        if _MENTION.search(_unquoted(c["body"])) and trusted(c, can)
    ]


def _outside(
    t: Target, gh: GH, said: list[dict[str, Any]] | None = None
) -> dict[str, Any] | None:
    for c in comments(t, gh) if said is None else said:
        if c["login"] == f"{t.bot}[bot]" and c["body"].startswith(render.OUTSIDE):
            return c
    return None


def _upsert_outside(
    t: Target,
    gh: GH,
    body: str,
    *,
    created: bool,
    said: list[dict[str, Any]] | None = None,
) -> None:
    c = _outside(t, gh, said)
    if c is not None:
        write(gh, "PATCH", f"repos/{t.repo}/issues/comments/{c['id']}", {"body": body})
    elif created:
        write(gh, "POST", f"repos/{t.repo}/issues/{t.pr}/comments", {"body": body})


def recheck(t: Target, gh: GH, can: Authority) -> None:
    """Runs `rescore` once the check run of the target completes, for a dismissal that
    found it running. The head has its review, so a failure only warns."""
    try:
        run = f"repos/{t.repo}/check-runs/{t.check_run}"
        key = gh("api", run, "--jq", ".external_id").strip()
        rescore(t, gh, threads(t, gh), key, can)
    except subprocess.CalledProcessError as e:
        print(
            f"::warning::Could not read dismissals after the review: {e}",
            file=sys.stderr,
        )


def rescore(t: Target, gh: GH, found: list[Thread], key: str, can: Authority) -> bool:
    """Scores the head 5/5 in a new check run when every finding of its newest review is
    dismissed by someone with write access, in the threads or in the bot's records, or
    withdrawn by the bot. Returns whether it did.

    :param key: The external ID of the review's check run, `<pr>:<base ref>`.
    """
    run = newest(t, gh, t.head, key)
    if run is None or run["conclusion"] != "success" or not current(run):
        return False
    if run["output"]["title"] == render.scored(5):
        return False
    listed = render.listed(run["output"]["text"] or "")
    if not listed:
        return False
    gone = {(d.path, d.title) for d in dismissals(t, gh, found, can)}
    if not listed <= gone:
        return False
    output = {
        "title": render.scored(5),
        "summary": f"{DISMISSED}\n\n{run['output']['summary']}",
        "text": run["output"]["text"],
    }
    payload = {
        "name": run["name"],
        "head_sha": t.head,
        "external_id": key,
        "details_url": t.run_url,
        "status": "completed",
        "conclusion": "success",
        "output": output,
    }
    write(gh, "POST", f"repos/{t.repo}/check-runs", payload)
    announce(t, gh)
    return True


def announce(t: Target, gh: GH) -> None:
    """Edits the bot's summary in the pull request body once the head scores 5/5
    without a new summary. The preview workflow reads a new score only on an edit of
    the body by the bot. The head has its score, so a failure only warns."""
    try:
        path = f"repos/{t.repo}/pulls/{t.pr}"
        body = gh("api", path, "--jq", '.body // ""').removesuffix("\n")
        # The body can hold an old summary after an edit by a person, and a summary that
        # the bot writes counts as its newest.
        block = next(iter(summaries(t, gh)), None)
        if block is not None:
            body = render.splice(body, render.passed(block, t.head))
            write(gh, "PATCH", path, {"body": body})
    except subprocess.CalledProcessError as e:
        print(f"::warning::Could not announce the score: {e}", file=sys.stderr)
