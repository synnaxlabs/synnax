#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Builds the Slack message and the step summary of an Agent - Nightly run.

The Slack message has one line per PR the run opened, grouped by review tier, and one
line per theme that opened no PR or did not finish. The step summary holds the full
report of each theme.

Usage: nightly_report.py --run-id <id> --run-url <url> --themes <json> --prs <json>
       --reports <dir> [--summary <file>]

The PRs file is the output of `gh pr list --json number,title,url,labels,body,
headRefName`. The reports folder holds `<theme>.md` and `<theme>.result` for each theme
that ran. The Slack payload goes to stdout.
"""

import argparse
import json
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

# Slack splits a message of more than about 4,000 characters into several posts.
MAX_LENGTH = 3_500
_TIERS = (
    ("review/human", "*Needs your review*"),
    ("", "*No tier label*"),
    ("review/bot", "*review/bot, merging on their own*"),
)


@dataclass(frozen=True, kw_only=True)
class PR:
    number: int
    title: str
    url: str
    tier: str
    theme: str


def _theme(pr: dict[str, Any], run_id: str, themes: list[str]) -> str:
    match = re.search(rf"Nightly run {re.escape(run_id)}: ([\w-]+)", pr["body"] or "")
    if match:
        return match.group(1)
    branch = pr["headRefName"].removeprefix("agent/nightly-")
    found = [t for t in themes if branch.startswith(f"{t}-")]
    return max(found, key=len) if found else "unknown theme"


def _tier(pr: dict[str, Any]) -> str:
    names = {label["name"] for label in pr["labels"]}
    return next((t for t, _ in _TIERS if t and t in names), "")


def parse_prs(raw: list[dict[str, Any]], run_id: str, themes: list[str]) -> list[PR]:
    """Returns the PRs of the run, in theme order and then by number."""
    prs = [
        PR(
            number=p["number"],
            title=p["title"],
            url=p["url"],
            tier=_tier(p),
            theme=_theme(p, run_id, themes),
        )
        for p in raw
    ]
    order = {t: i for i, t in enumerate(themes)}
    return sorted(prs, key=lambda p: (order.get(p.theme, len(themes)), p.number))


def _escape(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _line(pr: PR) -> str:
    return f"• <{pr.url}|#{pr.number}> {_escape(pr.title)} — {pr.theme}"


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


def slack_message(
    prs: list[PR], themes: list[str], results: dict[str, str], run_url: str
) -> str:
    """Returns the text of the one Slack message for the run."""
    head = f"*Nightly agents*: {len(prs)} PRs opened. <{run_url}|Run>"
    groups: list[list[str]] = []
    for tier, title in _TIERS:
        lines = [_line(p) for p in prs if p.tier == tier]
        if lines:
            groups.append(["", title, *lines])
    statuses = [
        s
        for t in themes
        if (s := theme_status(t, results.get(t), sum(p.theme == t for p in prs)))
    ]
    tail = ["", *statuses] if statuses else []
    lines = [head, *(line for g in groups for line in g), *tail]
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
        lines.insert(len(lines) - len(tail), more)
    return "\n".join(lines)


def summary(
    prs: list[PR], themes: list[str], results: dict[str, str], reports: dict[str, str]
) -> str:
    """Returns the step summary in Markdown, with the full report of each theme."""
    out = ["# Nightly agents", ""]
    out += [
        f"- [#{p.number}]({p.url}) {p.title} ({p.theme}, {p.tier or 'no tier'})"
        for p in prs
    ] or ["No PRs opened."]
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
    parser.add_argument("--summary", type=Path)
    args = parser.parse_args()
    themes: list[str] = json.loads(args.themes)
    prs = parse_prs(json.loads(args.prs.read_text()), args.run_id, themes)
    results = {t: r for t in themes if (r := _read(args.reports, t, ".result"))}
    reports = {t: r for t in themes if (r := _read(args.reports, t, ".md"))}
    if args.summary:
        with args.summary.open("a") as f:
            f.write(summary(prs, themes, results, reports))
    print(json.dumps({"text": slack_message(prs, themes, results, args.run_url)}))


if __name__ == "__main__":
    main()
