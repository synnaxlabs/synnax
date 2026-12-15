#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Builds the Slack message and the step summary of an Agent - Nightly run.

The Slack message has one line per PR the run opened that needs a person, grouped by
review tier, one line that counts the review/bot PRs, and one line per theme that
opened no PR or did not finish. `--stopped` is a line that says what stopped the agent
jobs, which goes after the themes. `--posted` is a directory of JSON lists of the
review/human PRs that earlier posts of the run listed: the message links the open ones
on one line in place of one line each. `--record` writes the review/human PRs the
message lists on their own lines. The step summary holds the full report of each theme.

Usage: nightly_report.py --run-id <id> --run-url <url> --themes <json> --prs <json>
       --reports <dir> --prompt-result <result> [--since <time>]
       [--stopped <text>] [--posted <dir>] [--record <file>] [--summary <file>]

The PRs file is the output of `gh pr list --json number,title,url,labels,body,
headRefName,createdAt,state` with no search, since the search index lags new PRs. A PR
belongs to the run when its body has the run line. A PR with no run line at all belongs
to the run when its branch is `agent/nightly-*` and it opened at or after `--since`.
The reports folder holds `<theme>.md` and `<theme>.result` for each theme that ran. The
Slack payload goes to stdout.
"""

import argparse
import json
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

# Slack splits a message of more than about 4,000 characters into several posts.
MAX_LENGTH = 3_500
_BOT = "review/bot"
# The tiers the message lists PR by PR. It counts the review/bot PRs on one line.
_TIERS = (
    ("review/human", "*Needs your review*"),
    ("", "*No tier label*"),
)


def bot_line(count: int) -> str:
    """Returns the one line that counts the review/bot PRs."""
    if count == 1:
        return f"1 {_BOT} PR merges on its own."
    return f"{count} {_BOT} PRs merge on their own."


@dataclass(frozen=True, kw_only=True)
class PR:
    number: int
    title: str
    url: str
    tier: str
    theme: str
    open: bool = True


_BRANCH = "agent/nightly-"


def _theme(
    pr: dict[str, Any], run_id: str, themes: list[str], since: str
) -> str | None:
    body = pr["body"] or ""
    match = re.search(rf"Nightly run {re.escape(run_id)}: ([\w-]+)", body)
    if match:
        return match.group(1)
    if (
        not since
        or re.search(r"Nightly run \d+", body)
        or not pr["headRefName"].startswith(_BRANCH)
        or pr["createdAt"] < since
    ):
        return None
    branch = pr["headRefName"].removeprefix(_BRANCH)
    found = [t for t in themes if branch.startswith(f"{t}-")]
    return max(found, key=len) if found else "unknown theme"


def _tier(pr: dict[str, Any]) -> str:
    names = {label["name"] for label in pr["labels"]}
    return next((t for t in ("review/human", _BOT) if t in names), "")


def parse_prs(
    raw: list[dict[str, Any]], run_id: str, themes: list[str], since: str
) -> list[PR]:
    """Returns the PRs of the run, in theme order and then by number. `since` is an ISO
    8601 UTC time, or empty to keep only the PRs with the run line."""
    prs = [
        PR(
            number=p["number"],
            title=p["title"],
            url=p["url"],
            tier=_tier(p),
            theme=t,
            open=p.get("state", "OPEN") == "OPEN",
        )
        for p in raw
        if (t := _theme(p, run_id, themes, since))
    ]
    order = {t: i for i, t in enumerate(themes)}
    return sorted(prs, key=lambda p: (order.get(p.theme, len(themes)), p.number))


def _escape(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _line(pr: PR) -> str:
    return f"• <{pr.url}|#{pr.number}> {_escape(pr.title)} — {pr.theme}"


def waiting_line(links: list[str]) -> str:
    """Returns the line that links the open review/human PRs an earlier post of the run
    listed."""
    verb = "waits" if len(links) == 1 else "wait"
    return f"{len(links)} more from an earlier post still {verb}: {', '.join(links)}"


def read_posted(directory: Path | None) -> set[int]:
    """Returns the PR numbers that the earlier posts of the run listed, from the JSON
    lists of numbers in the directory. A missing or bad file lists none."""
    posted: set[int] = set()
    for path in sorted(directory.rglob("*.json")) if directory else []:
        try:
            raw = json.loads(path.read_text())
        except (OSError, ValueError):
            continue
        if isinstance(raw, list):
            posted.update(n for n in raw if isinstance(n, int))
    return posted


def listed(prs: list[PR], text: str) -> list[int]:
    """Returns the review/human PRs that the message lists on their own lines. The
    length limit can drop a line, so a PR counts only when its line is in the text."""
    return [
        p.number
        for p in prs
        if p.tier == "review/human" and f"• <{p.url}|#{p.number}>" in text
    ]


def theme_status(theme: str, result: str | None, opened: int) -> str | None:
    """Returns the line for a theme with no PR or no finish, or None when it opened
    PRs and finished."""
    if result is None:
        return f"{theme}: did not run"
    if result != "success":
        return f"{theme}: did not finish ({result})"
    if opened == 0:
        return f"{theme}: no PR"
    return None


def _no_agent(prompt_result: str) -> str:
    return f"No agent ran ({prompt_result})."


def slack_message(
    prs: list[PR],
    themes: list[str],
    results: dict[str, str],
    run_url: str,
    prompt_result: str,
    posted: set[int] | None = None,
    stopped: str = "",
) -> str:
    """Returns the text of the one Slack message for the run. `prompt_result` is the
    result of the job that lists the themes, and `stopped` says what stopped the agent
    jobs. The review/human PRs in `posted`, which an
    earlier post of the run listed, share one line."""
    head = f"*Nightly agents*: {len(prs)} PRs opened. <{run_url}|Run>"
    posted = posted or set()
    waiting = [
        f"<{p.url}|#{p.number}>"
        for p in prs
        if p.tier == "review/human" and p.number in posted and p.open
    ]
    groups: list[list[str]] = []
    for tier, title in _TIERS:
        mine = [p for p in prs if p.tier == tier]
        lines = [_line(p) for p in mine if tier == "" or p.number not in posted]
        if tier and waiting:
            lines.append(waiting_line(waiting))
        if lines:
            groups.append(["", title, *lines])
    bots = sum(p.tier == _BOT for p in prs)
    bot_group = ["", bot_line(bots)] if bots else []
    statuses = [
        s
        for t in themes
        if (s := theme_status(t, results.get(t), sum(p.theme == t for p in prs)))
    ]
    if not themes:
        statuses = [_no_agent(prompt_result)]
    if stopped:
        statuses.append(stopped)
    tail = ["", *statuses] if statuses else []
    lines = [head, *(line for g in groups for line in g), *bot_group, *tail]
    dropped = 0
    # Drops PRs from the end of the lowest tier first, so the PRs that need a person
    # stay in the message.
    while len("\n".join(lines)) > MAX_LENGTH:
        bullets = [i for i, line in enumerate(lines) if line.startswith("• ")]
        if not bullets:
            break
        del lines[bullets[-1]]
        dropped += 1
    if dropped:
        more = f"…and {dropped} more PRs, listed in the run summary."
        lines.insert(len(lines) - len(bot_group) - len(tail), more)
    return "\n".join(lines)


def summary(
    prs: list[PR],
    themes: list[str],
    results: dict[str, str],
    reports: dict[str, str],
    prompt_result: str,
) -> str:
    """Returns the step summary in Markdown, with the full report of each theme."""
    out = ["# Nightly agents", ""]
    out += [
        f"- [#{p.number}]({p.url}) {p.title} ({p.theme}, {p.tier or 'no tier'})"
        for p in prs
    ] or ["No PRs opened."]
    if not themes:
        out += ["", _no_agent(prompt_result)]
    for theme in themes:
        result = results.get(theme)
        out += ["", f"## {theme}", ""]
        if result is None:
            out.append("Did not run.")
            continue
        if result != "success":
            out += [f"The agent did not finish ({result}).", ""]
        out.append(reports.get(theme, "").strip() or "No report.")
    return "\n".join(out) + "\n"


def _read(folder: Path, theme: str, suffix: str) -> str | None:
    path = folder / f"{theme}{suffix}"
    return path.read_text().strip() if path.is_file() else None


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--run-url", required=True)
    parser.add_argument("--themes", required=True, help="JSON list of themes")
    parser.add_argument("--prs", required=True, type=Path)
    parser.add_argument("--reports", required=True, type=Path)
    parser.add_argument("--prompt-result", required=True)
    parser.add_argument("--since", default="", help="ISO 8601 UTC run start")
    parser.add_argument("--stopped", default="", help="what stopped the agent jobs")
    parser.add_argument("--posted", type=Path, help="earlier posts' PR lists")
    parser.add_argument("--record", type=Path, help="file for this post's PR list")
    parser.add_argument("--summary", type=Path)
    args = parser.parse_args()
    themes: list[str] = json.loads(args.themes)
    raw = json.loads(args.prs.read_text())
    prs = parse_prs(raw, args.run_id, themes, args.since)
    posted = read_posted(args.posted)
    results = {t: r for t in themes if (r := _read(args.reports, t, ".result"))}
    reports = {t: r for t in themes if (r := _read(args.reports, t, ".md"))}
    if args.summary:
        with args.summary.open("a") as f:
            f.write(summary(prs, themes, results, reports, args.prompt_result))
    text = slack_message(
        prs,
        themes,
        results,
        args.run_url,
        args.prompt_result,
        posted,
        args.stopped,
    )
    if args.record:
        args.record.write_text(json.dumps(listed(prs, text)))
    print(json.dumps({"text": text}))


if __name__ == "__main__":
    main()
