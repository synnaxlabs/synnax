#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass, field, replace
from typing import Any

SEVERITIES = ("P0", "P1", "P2")

_TEXT = {"type": "string"}
_LINE = {"type": "integer", "minimum": 1}
SCHEMA: dict[str, Any] = {
    "type": "object",
    "additionalProperties": False,
    "required": ["score", "verdict", "summary", "findings", "fixed"],
    "properties": {
        "score": {"type": "integer", "minimum": 1, "maximum": 5},
        "verdict": _TEXT,
        "summary": {"type": "array", "items": _TEXT},
        "findings": {
            "type": "array",
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["severity", "title", "body", "path", "line"],
                "properties": {
                    "severity": {"enum": list(SEVERITIES)},
                    "title": _TEXT,
                    "body": _TEXT,
                    "path": _TEXT,
                    "line": _LINE,
                    "start_line": _LINE,
                    "suggestion": _TEXT,
                    "rule": _TEXT,
                },
            },
        },
        "fixed": {
            "type": "array",
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["path", "title", "reason"],
                "properties": {"path": _TEXT, "title": _TEXT, "reason": _TEXT},
            },
        },
    },
}
"""The JSON Schema of the review the reviewer writes, which parse reads."""


@dataclass(frozen=True, kw_only=True)
class Finding:
    """One problem the reviewer found, anchored to lines of a file at the head."""

    severity: str
    title: str
    body: str
    path: str
    line: int
    start_line: int | None = None
    suggestion: str | None = None
    """Replacement text for lines start_line through line."""
    rule: str | None = None
    """Repository path of the document that states the rule the finding enforces."""

    @property
    def lines(self) -> range:
        start = self.line if self.start_line is None else self.start_line
        return range(start, self.line + 1)


@dataclass(frozen=True, kw_only=True)
class Fix:
    """An earlier finding that the reviewer found fixed."""

    path: str
    title: str
    reason: str
    """The code that fixed the finding, in one sentence."""


@dataclass(frozen=True, kw_only=True)
class Dismissal:
    """A finding that someone with write access told the bot to stop reporting on a
    pull request, or that the bot withdrew after a rebuttal."""

    path: str
    title: str
    reason: str
    """What the member wrote beside the command, or the bot's reason to withdraw. It
    can be empty."""
    withdrawn: bool = False
    """The bot withdrew the finding, and no member dismissed it."""


@dataclass(frozen=True, kw_only=True)
class Review:
    score: int
    """Confidence that the pull request is safe to merge, from 1 to 5."""
    verdict: str
    summary: list[str]
    findings: list[Finding]
    fixed: list[Fix] = field(default_factory=list)
    """The earlier findings still open that the review found fixed."""


def _ordered(f: Finding) -> Finding:
    # A JSON Schema cannot compare two fields, so Claude Code accepts a reversed range.
    if f.start_line is None or f.start_line <= f.line:
        return f
    return replace(f, start_line=f.line, line=f.start_line)


def parse(data: dict[str, Any]) -> Review:
    """Builds a review from the JSON the reviewer wrote. A finding whose start_line is
    after its line gets the two in order.

    :raises TypeError: If a finding or a fix has a missing or unknown field.
    :raises ValueError: If the score, a severity, or a line range is out of range.
    """
    review = Review(
        score=data["score"],
        verdict=data["verdict"],
        summary=list(data["summary"]),
        findings=[_ordered(Finding(**f)) for f in data["findings"]],
        fixed=[Fix(**f) for f in data["fixed"]],
    )
    if not 1 <= review.score <= 5:
        raise ValueError(f"score {review.score} is not between 1 and 5")
    for f in review.findings:
        if f.severity not in SEVERITIES:
            raise ValueError(f"severity {f.severity!r} is not one of {SEVERITIES}")
        if f.line < 1 or not 1 <= f.lines.start <= f.line:
            raise ValueError(f"lines {f.start_line}-{f.line} of {f.path} are invalid")
    return review
