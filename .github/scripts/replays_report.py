#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Files the problems that the weekly recording triage agent found as Linear issues.

Usage: replays_report.py [--dry-run]

Decrypts REPORT, the agent's report, with the GPG private key in REPORT_PRIVATE_KEY.
The report is the JSON object that .github/agents/replays.md sets. Each problem names
its PostHog sources: Replay Vision groups and error tracking issues. A Linear issue
that links a source is the problem's issue:

- An open issue gets the missing links and a comment with this week's recordings.
- A canceled or duplicate issue means someone declined the problem, so it is skipped.
- With neither, a new issue in the SY team gets the problem, its labels, and its links.
  An issue that an agent can fix also gets its cause under `## Agent`, but never the
  agent-ready label. A person checks the title and the cause, then adds the label, which
  starts an agent on it (see dispatch_agents.py).

A failed problem does not stop the others. A rerun of the job retries it: the pass only
links the sources to an issue that this run already changed, and files each issue under
an ID that the run and the sources set, so it finds an issue that a failed attempt left
unlinked.

--dry-run changes nothing in Linear but files one issue, with no labels, that lists
what a real pass would do. Posts the counts, the issue links, and the failures to
Slack. Prints counts and fixed reasons only, because logs on a public repository are
public. Exits non-zero when the report is missing or does not decrypt or parse, or a
problem failed.

Environment: REPORT, REPORT_PRIVATE_KEY, LINEAR_CLIENT_ID, LINEAR_CLIENT_SECRET,
SLACK_WEBHOOK_URL, and RUN_URL.
"""

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import uuid
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any

from linear_app import (
    LABEL,
    TEAM,
    OpenToken,
    Send,
    file_issue,
    linear,
    linear_token,
    post,
)

POSTHOG = "https://us.posthog.com"
PROJECT = 621680
UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
# The last label needs letters, so a package version such as pkg@0.46.2 passes.
EMAIL = re.compile(r"[\w.+-]+@[\w-]+(\.[\w-]+)*\.[A-Za-z]{2,}\b")
CAUSE = re.compile(r"[\w.-]+(/[\w.-]+)*:\d+")
SECTIONS = ("## Problem", "## Reproduce", "## Done when")
RECORDINGS = 5
# Tries to file an issue with all its links. Each step is safe to repeat.
TRIES = 3
# Workflow state types. The rest are open.
CLOSED = {"completed", "canceled", "duplicate"}
DECLINED = {"canceled", "duplicate"}
ACTIONS = ("file", "update", "skip", "done")
# The dispatcher logs the title and the cause in public, so a person checks them first.
APPROVE = (
    "To start an agent on this issue, check that the title and the cause name no "
    f"customer, no person, and nothing a user typed, then add the `{LABEL}` label."
)

LINKED_QUERY = """
query($url: String!, $run: String!) {
  attachmentsForURL(url: $url, first: 50, includeArchived: true) {
    nodes {
      issue {
        id identifier url description state { type }
        comments(filter: {body: {contains: $run}}) { nodes { id } }
      }
    }
  }
}
"""

FIND_QUERY = """
query($id: ID!) {
  issues(filter: {id: {eq: $id}}, includeArchived: true) { nodes { id url } }
}
"""

LABELS_QUERY = """
query($names: [String!]!, $team: String!) {
  issueLabels(first: 250, filter: {
    name: {in: $names},
    or: [{team: {null: true}}, {team: {key: {eq: $team}}}]
  }) {
    nodes { id name parent { name } }
  }
}
"""

ATTACH = """
mutation($input: AttachmentCreateInput!) { attachmentCreate(input: $input) { success } }
"""

COMMENT = """
mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success } }
"""

# Label IDs by parent group name, None for no group, and label name.
Labels = dict[tuple[str | None, str], str]


class Invalid(ValueError):
    """The report breaks the format. The message never quotes the report."""


class Failed(Exception):
    """Linear failed on a problem. The reason quotes nothing. issue is the URL of an
    issue that the problem left half done."""

    def __init__(self, reason: str, issue: str | None = None) -> None:
        super().__init__(reason)
        self.issue = issue


@dataclass(frozen=True)
class Source:
    url: str
    title: str


@dataclass(frozen=True)
class Problem:
    # The problem's place in the report, counted from one.
    number: int
    sources: tuple[Source, ...]
    title: str
    package: str
    area: str | None
    description: str
    recordings: tuple[str, ...]
    # The `path:line` of the cause, set only when an agent can fix the problem.
    cause: str | None


@dataclass
class Report:
    checked: int
    problems: list[Problem]
    rejected: list[str] = field(default_factory=list)
    # The number of each problem that Linear failed on, with its error.
    failed: list[tuple[int, Failed]] = field(default_factory=list)


@dataclass(frozen=True)
class Plan:
    """What a pass does with one problem: file, update, skip, or only link ("done")
    when an earlier attempt of this run changed its issue."""

    action: str
    problem: Problem
    labels: tuple[str, ...] = ()
    # The open issue to update, or the issue that declined the problem.
    issue: dict[str, Any] | None = None
    # The URLs of completed issues that linked the problem before.
    earlier: tuple[str, ...] = ()


def decrypt(armor: str, key: str) -> str:
    """Decrypts the ASCII armor with the armored GPG private key."""
    # A short home, since the gpg-agent socket path has a length limit.
    with tempfile.TemporaryDirectory(dir="/tmp") as home:
        try:
            out = ""
            for args, text in ((["--import"], key), (["--decrypt"], armor)):
                cmd = ["gpg", "--homedir", home, "--batch", "--quiet", *args]
                done = subprocess.run(cmd, input=text, capture_output=True, text=True)
                if done.returncode != 0:
                    raise RuntimeError(f"gpg failed: {done.stderr.strip()}")
                out = done.stdout
        finally:
            subprocess.run(["gpgconf", "--homedir", home, "--kill", "all"], check=True)
    return out


def _text(entry: dict[str, Any], key: str) -> str:
    value = entry.get(key)
    if not isinstance(value, str) or not value.strip():
        raise Invalid(f"{key} is not a string")
    if EMAIL.search(value):
        raise Invalid(f"{key} holds an email address")
    return value.strip()


def _ids(entry: dict[str, Any], key: str) -> list[str]:
    value = entry.get(key, [])
    if not isinstance(value, list) or not all(
        isinstance(v, str) and UUID.fullmatch(v) for v in value
    ):
        raise Invalid(f"{key} is not a list of PostHog IDs")
    return value


def _recording(value: Any) -> str:
    session = value.get("session") if isinstance(value, dict) else None
    second = value.get("second") if isinstance(value, dict) else None
    if not isinstance(session, str) or not UUID.fullmatch(session):
        raise Invalid("a recording has no session ID")
    if type(second) is not int or second < 0:
        raise Invalid("a recording has no second")
    return f"{POSTHOG}/project/{PROJECT}/replay/{session}?t={second}"


def parse_problem(number: int, entry: Any) -> Problem:
    """Parses one problem of the report. Raises Invalid when it breaks the format."""
    if not isinstance(entry, dict):
        raise Invalid("a problem is not an object")
    groups = _ids(entry, "groups")
    errors = _ids(entry, "error_issues")
    sources = [
        Source(
            f"{POSTHOG}/api/projects/{PROJECT}/vision/groups/{g}/",
            "Replay Vision group",
        )
        for g in groups
    ] + [
        Source(
            f"{POSTHOG}/project/{PROJECT}/error-tracking/{e}", "Error tracking issue"
        )
        for e in errors
    ]
    if not sources:
        raise Invalid("a problem names no group or error tracking issue")
    description = _text(entry, "description")
    for section in SECTIONS:
        if not re.search(rf"^{section}\s*$", description, re.MULTILINE):
            raise Invalid(f"the description has no {section}")
    recordings = entry.get("recordings")
    if not isinstance(recordings, list) or not recordings:
        raise Invalid("a problem has no recording")
    agent_fixable = entry.get("agent_fixable")
    if not isinstance(agent_fixable, bool):
        raise Invalid("agent_fixable is not a boolean")
    cause = entry.get("cause")
    if agent_fixable and not (isinstance(cause, str) and CAUSE.fullmatch(cause)):
        raise Invalid("an agent-fixable problem has no cause at path:line")
    return Problem(
        number=number,
        sources=tuple(sources),
        title=_text(entry, "title"),
        package=_text(entry, "package"),
        area=None if entry.get("area") is None else _text(entry, "area"),
        description=description,
        recordings=tuple(_recording(r) for r in recordings[:RECORDINGS]),
        cause=cause if agent_fixable else None,
    )


FENCE = re.compile(r"^```(?:json)?[ \t]*\n(.*?)\n```[ \t]*$", re.MULTILINE | re.DOTALL)


def is_report(value: Any) -> bool:
    return isinstance(value, dict) and ("checked" in value or "problems" in value)


def json_value(text: str) -> Any:
    """Returns the JSON of the report: the whole text, else the last fenced block or
    the first object in the text that has a report's keys, since a model can write
    prose around its JSON. Raises Invalid with a reason that tells an empty report from
    prose and from broken JSON, and quotes none of it."""
    if not text:
        raise Invalid("the report is empty")
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        pass
    for block in reversed([m[1] for m in FENCE.finditer(text)]):
        try:
            if is_report(value := json.loads(block)):
                return value
        except json.JSONDecodeError:
            pass
    decoder = json.JSONDecoder()
    start = text.find("{")
    while start != -1:
        try:
            if is_report(value := decoder.raw_decode(text, start)[0]):
                return value
        except json.JSONDecodeError:
            pass
        start = text.find("{", start + 1)
    if "{" in text:
        raise Invalid(f"the report holds JSON that does not parse ({len(text)} chars)")
    raise Invalid(f"the report is prose with no JSON ({len(text)} chars)")


def parse(text: str) -> Report:
    """Parses the agent's report. Keeps each valid problem and the reason each other
    one was rejected. Raises Invalid when the report as a whole breaks the format."""
    data = json_value(text.strip())
    if not isinstance(data, dict):
        raise Invalid("the report is not an object")
    checked, entries = data.get("checked"), data.get("problems")
    if type(checked) is not int or not isinstance(entries, list):
        raise Invalid("the report has no checked count or problems list")
    report = Report(checked, [])
    seen: set[Source] = set()
    for i, entry in enumerate(entries, 1):
        try:
            problem = parse_problem(i, entry)
        except Invalid as e:
            report.rejected.append(f"problem {i}: {e}")
            continue
        # Two problems with one source would both file an issue.
        if seen & set(problem.sources):
            report.rejected.append(f"problem {i}: a source is in an earlier problem")
            continue
        seen |= set(problem.sources)
        report.problems.append(problem)
    return report


def find_labels(send: Send, token: str, problems: list[Problem]) -> Labels:
    """Returns the SY and workspace labels that the problems can use. Raises
    RuntimeError when Linear has no Type/Bug label."""
    names = {"Bug"} | {p.package for p in problems}
    names |= {p.area for p in problems if p.area}
    variables = {"names": sorted(names), "team": TEAM}
    nodes = linear(send, token, LABELS_QUERY, variables)["issueLabels"]["nodes"]
    labels = {((n["parent"] or {}).get("name"), n["name"]): n["id"] for n in nodes}
    if ("Type", "Bug") not in labels:
        raise RuntimeError("Linear has no Type/Bug label")
    return labels


def label_ids(problem: Problem, labels: Labels) -> tuple[str, ...]:
    """Returns the problem's Type, Package, and Area label IDs. Raises Invalid when its
    package or area is not a label."""
    ids = [labels[("Type", "Bug")]]
    if ("Package", problem.package) not in labels:
        raise Invalid("the package is not a Package label")
    ids.append(labels[("Package", problem.package)])
    if problem.area is not None:
        if ("Area", problem.area) not in labels:
            raise Invalid("the area is not an Area label")
        ids.append(labels[("Area", problem.area)])
    return tuple(ids)


def linked(
    send: Send, token: str, problem: Problem, run_url: str
) -> list[dict[str, Any]]:
    """Returns the issues that link any of the problem's sources, archived included,
    each with its comments that name the run."""
    issues: dict[str, dict[str, Any]] = {}
    for source in problem.sources:
        variables = {"url": source.url, "run": run_url}
        nodes = linear(send, token, LINKED_QUERY, variables)
        for node in nodes["attachmentsForURL"]["nodes"]:
            issues[node["issue"]["id"]] = node["issue"]
    return list(issues.values())


def plan(
    problem: Problem,
    labels: tuple[str, ...],
    issues: list[dict[str, Any]],
    run_url: str,
) -> Plan:
    """Decides what to do with a problem from the issues that link its sources."""
    states = [(i, i["state"]["type"]) for i in issues]
    if open_ := [i for i, s in states if s not in CLOSED]:
        for i in open_:
            if run_url in (i["description"] or "") or i["comments"]["nodes"]:
                return Plan("done", problem, labels, i)
        return Plan("update", problem, labels, open_[0])
    if declined := [i for i, s in states if s in DECLINED]:
        return Plan("skip", problem, labels, declined[0])
    earlier = tuple(i["url"] for i in issues)
    return Plan("file", problem, labels, earlier=earlier)


def body(p: Plan, run_url: str) -> str:
    """Returns the description of a new issue."""
    lines = [p.problem.description]
    if p.problem.cause is not None:
        lines += ["", "## Agent", "", f"- Cause: `{p.problem.cause}`", "", APPROVE]
    lines += ["", "## Recordings", ""]
    lines += [f"- {url}" for url in p.problem.recordings]
    if p.earlier:
        lines += ["", f"Seen again after {', '.join(p.earlier)} closed."]
    lines += ["", f"Filed by the weekly recording triage: {run_url}"]
    return "\n".join(lines)


def comment(p: Plan, run_url: str) -> str:
    """Returns the comment for an open issue that a problem was seen again."""
    date = datetime.now(UTC).date().isoformat()
    lines = [f"Seen again in the week before {date}:", ""]
    lines += [f"- {url}" for url in p.problem.recordings]
    lines += ["", f"From the weekly recording triage: {run_url}"]
    return "\n".join(lines)


def attach(send: Send, token: str, issue_id: str, sources: tuple[Source, ...]) -> None:
    """Links each source. Linear updates an attachment with the same URL in place."""
    for source in sources:
        attachment = {"issueId": issue_id, "url": source.url, "title": source.title}
        linear(send, token, ATTACH, {"input": attachment})


def new_issue_id(p: Plan, run_url: str) -> str:
    """Returns the ID of the problem's new issue, the same on each attempt of a run."""
    sources = sorted(s.url for s in p.problem.sources)
    digest = hashlib.sha256("\n".join([run_url, *sources]).encode()).digest()
    return str(uuid.UUID(bytes=digest[:16], version=4))


def file_linked(
    send: Send, token: str, p: Plan, run_url: str, sleep: Callable[[float], None]
) -> str:
    """Files the problem's issue with all its links and returns its URL. Raises Failed
    after TRIES tries."""
    issue_id = new_issue_id(p, run_url)
    url = None
    for attempt in range(TRIES):
        if attempt:
            sleep(2**attempt)
        try:
            # A create that timed out can still have filed the issue.
            found = linear(send, token, FIND_QUERY, {"id": issue_id})["issues"]["nodes"]
            if found:
                url = found[0]["url"]
            else:
                text = body(p, run_url)
                title = p.problem.title
                filed = file_issue(send, token, title, text, p.labels, issue_id)
                url = filed["url"]
            attach(send, token, issue_id, p.problem.sources)
            return url
        except (OSError, RuntimeError):
            continue
    if url is None:
        raise Failed("Linear failed to file it")
    raise Failed("Linear filed it without all its links", url)


def apply(
    send: Send, token: str, p: Plan, run_url: str, sleep: Callable[[float], None]
) -> str | None:
    """Files, updates, or links the problem's issue and returns the URL of a new one.
    Raises Failed when Linear fails."""
    if p.action == "file":
        return file_linked(send, token, p, run_url, sleep)
    if p.action in ("update", "done") and p.issue is not None:
        try:
            # An earlier attempt can have filed the issue with only some links.
            attach(send, token, p.issue["id"], p.problem.sources)
            if p.action == "update":
                note = {"issueId": p.issue["id"], "body": comment(p, run_url)}
                linear(send, token, COMMENT, {"input": note})
        except (OSError, RuntimeError):
            raise Failed("Linear failed to update its issue", p.issue["url"]) from None
    return None


def filed(p: Plan, run_url: str) -> bool:
    """Returns whether this run files, or an earlier attempt of it filed, the issue."""
    if p.action == "done" and p.issue is not None:
        return run_url in (p.issue["description"] or "")
    return p.action == "file"


def to_approve(plans: list[Plan], run_url: str) -> int:
    """Returns the number of issues this run filed that wait for a person to start an
    agent."""
    return sum(filed(p, run_url) and p.problem.cause is not None for p in plans)


def summary(plans: list[Plan], report: Report, run_url: str) -> str:
    """Returns the description of the dry run issue."""
    lines = [
        "A dry run of the weekly recording triage. A real pass would do the following.",
        "",
        f"Checked: {report.checked}. Rejected: {len(report.rejected)}. "
        f"To approve for an agent: {to_approve(plans, run_url)}. Run: {run_url}",
    ]
    lines += [f"- Rejected {reason}." for reason in report.rejected]
    for p in plans:
        lines += ["", "---", ""]
        if p.action == "file":
            lines += [f"# File: {p.problem.title}", "", body(p, run_url)]
        elif p.action == "update" and p.issue is not None:
            lines += [f"# Update {p.issue['identifier']}", "", comment(p, run_url)]
        elif p.action == "done" and p.issue is not None:
            lines += [f"# Done in {p.issue['identifier']} by an earlier attempt"]
        elif p.issue is not None:
            lines += [f"# Skip: declined in {p.issue['identifier']}"]
    return "\n".join(lines)


def publish(
    send: Send,
    open_token: OpenToken,
    report: Report,
    env: dict[str, str],
    *,
    dry_run: bool,
    sleep: Callable[[float], None] = time.sleep,
) -> list[Plan]:
    """Files, updates, or skips each problem, or files the dry run issue, and posts
    the counts, the new issues, and the failures to Slack. Returns the plans that did
    not fail."""
    run_url = env["RUN_URL"]
    plans: list[Plan] = []
    urls: list[str] = []
    try:
        with open_token() as token:
            labels = find_labels(send, token, report.problems)
            for problem in report.problems:
                try:
                    ids = label_ids(problem, labels)
                except Invalid as e:
                    report.rejected.append(f"problem {problem.number}: {e}")
                    continue
                try:
                    issues = linked(send, token, problem, run_url)
                except (OSError, RuntimeError):
                    failed = Failed("Linear failed to find its issue")
                    report.failed.append((problem.number, failed))
                    continue
                plans.append(plan(problem, ids, issues, run_url))
            if dry_run:
                date = datetime.now(UTC).date().isoformat()
                title = f"Recording triage dry run {date}: {len(plans)} problems"
                issue = file_issue(send, token, title, summary(plans, report, run_url))
                urls.append(issue["url"])
            else:
                for p in plans:
                    try:
                        if url := apply(send, token, p, run_url, sleep):
                            urls.append(url)
                    except Failed as e:
                        report.failed.append((p.problem.number, e))
    except (OSError, RuntimeError):
        text = f"Weekly recording triage failed to update Linear: {run_url}"
        send(env["SLACK_WEBHOOK_URL"], {"text": text}, {})
        raise
    numbers = {number for number, _ in report.failed}
    plans = [p for p in plans if p.problem.number not in numbers]
    count = {a: sum(p.action == a for p in plans) for a in ACTIONS}
    lines = [
        f"Weekly recording triage{' dry run' if dry_run else ''}: "
        f"{report.checked} checked, {count['file']} new, "
        f"{to_approve(plans, run_url)} to approve for an agent, "
        f"{count['update']} seen again, "
        f"{count['skip']} declined, {len(report.rejected)} rejected, "
        f"{len(report.failed)} failed.",
        *urls,
    ]
    if count["done"]:
        lines.append(f"Done by an earlier attempt of this run: {count['done']}.")
    for number, failure in report.failed:
        lines.append(
            f"Problem {number}: {failure}."
            + (f" {failure.issue}" if failure.issue else "")
        )
    if report.failed:
        lines.append(f"Rerun the failed job to try them again: {run_url}")
    send(env["SLACK_WEBHOOK_URL"], {"text": "\n".join(lines)}, {})
    return plans


def main(
    argv: list[str],
    send: Send = post,
    open_token: OpenToken = linear_token,
    sleep: Callable[[float], None] = time.sleep,
) -> int:
    p = argparse.ArgumentParser()
    p.add_argument("--dry-run", action="store_true")
    args = p.parse_args(argv)
    env = dict(os.environ)
    try:
        if not env.get("REPORT"):
            raise Invalid("the agent run gave no report")
        report = parse(decrypt(env["REPORT"], env["REPORT_PRIVATE_KEY"]))
    except (Invalid, RuntimeError) as e:
        print(e, file=sys.stderr)
        text = f"Weekly recording triage failed: {e}. {env.get('RUN_URL', '')}"
        send(env["SLACK_WEBHOOK_URL"], {"text": text}, {})
        return 1
    plans = publish(send, open_token, report, env, dry_run=args.dry_run, sleep=sleep)
    for reason in report.rejected:
        print(f"Rejected {reason}")
    # An issue URL holds its title, so the log gives the reason alone.
    for number, failure in report.failed:
        print(f"Failed problem {number}: {failure}")
    for action in ACTIONS:
        print(f"{action}: {sum(p.action == action for p in plans)}")
    print(
        f"checked: {report.checked}, rejected: {len(report.rejected)}, "
        f"failed: {len(report.failed)}"
    )
    return 1 if report.failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
