#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints each job that a fork's pull request can start on a self-hosted runner.

    python3 fork_runners.py [workflows directory]

A self-hosted runner keeps its disk between jobs, so a fork's code must not reach one.
The check reads each workflow that a pull request event starts, follows each call to a
workflow of the repository, and evaluates each job's condition and runner as a fork's
pull request sees them. A job runs unless its condition is false, and then each of its
runners must be a GitHub-hosted label. A value the check cannot know, such as the output
of another job, can be any value. It exits with 1 when it prints a job.
"""

import itertools
import json
import re
import sys
from collections.abc import Callable, Iterable
from pathlib import Path
from typing import Any

import yaml

WORKFLOWS = Path(__file__).resolve().parent.parent / "workflows"
FORK_EVENTS = frozenset(
    {
        "pull_request",
        "pull_request_review",
        "pull_request_review_comment",
        "pull_request_target",
        "workflow_run",
    }
)
REPOSITORY = "synnaxlabs/synnax"
FORK = "contributor/synnax"
HOSTED = re.compile(
    r"ubuntu-(latest|\d\d\.\d\d)(-arm)?|windows-(latest|\d{4}|11-arm)"
    r"|macos-(latest|\d\d)(-intel)?"
)
LOCAL_CALL = "./.github/workflows/"


class _Unknown:
    """A value the check cannot know."""

    def __repr__(self) -> str:
        return "an unknown value"


UNKNOWN = _Unknown()


class ExpressionError(ValueError):
    """An expression the check cannot parse."""


class Context(dict[str, Any]):
    """An expression context. A missing key of an open context is unknown, and of a
    closed one is null."""

    def __init__(self, values: dict[str, Any] | None = None, *, open: bool) -> None:
        super().__init__(values or {})
        self.open = open


class Choice(list[Any]):
    """The values a context key can have."""


def _truth(value: Any) -> bool | None:
    if value is UNKNOWN:
        return None
    if value is None or value is False:
        return False
    if isinstance(value, bool):
        return True
    if isinstance(value, (int, float)):
        return value != 0
    if isinstance(value, str):
        return value != ""
    return True


def _number(value: Any) -> float:
    if value is None:
        return 0.0
    if isinstance(value, (bool, int, float)):
        return float(value)
    if isinstance(value, str):
        try:
            return float(value) if value.strip() else 0.0
        except ValueError:
            return float("nan")
    return float("nan")


def _equal(a: Any, b: Any) -> bool:
    if isinstance(a, str) and isinstance(b, str):
        return a.lower() == b.lower()
    if isinstance(a, (dict, list)) or isinstance(b, (dict, list)):
        return a is b
    if type(a) is type(b):
        return bool(a == b)
    return _number(a) == _number(b)


def _text(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, float) and value.is_integer():
        return str(int(value))
    if isinstance(value, (str, int, float)):
        return str(value)
    return json.dumps(value)


def _get(value: Any, key: Any) -> list[Any]:
    if value is UNKNOWN or key is UNKNOWN:
        return [UNKNOWN]
    if isinstance(value, Context):
        found = value.get(key, UNKNOWN if value.open else None)
        return list(found) if isinstance(found, Choice) else [found]
    if isinstance(value, dict):
        return [list(value.values()) if key == "*" else value.get(key)]
    if isinstance(value, list):
        if key == "*":
            return [value]
        if isinstance(key, (int, float)) and not isinstance(key, bool):
            index = int(key)
            return [value[index] if 0 <= index < len(value) else None]
        items = [_get(item, key) for item in value]
        return (
            [[found[0] for found in items]]
            if all(len(found) == 1 and found[0] is not UNKNOWN for found in items)
            else [UNKNOWN]
        )
    return [None]


def _from_json(text: Any) -> Any:
    if not isinstance(text, str):
        return UNKNOWN
    try:
        return json.loads(text)
    except ValueError:
        return UNKNOWN


def _format(template: Any, *args: Any) -> Any:
    if not isinstance(template, str):
        return UNKNOWN
    out = template.replace("{{", "\0").replace("}}", "\1")
    for i, arg in enumerate(args):
        out = out.replace(f"{{{i}}}", _text(arg))
    return out.replace("\0", "{").replace("\1", "}")


def _contains(search: Any, item: Any) -> bool:
    if isinstance(search, list):
        return any(_equal(element, item) for element in search)
    return _text(item).lower() in _text(search).lower()


FUNCTIONS: dict[str, Callable[..., Any]] = {
    "always": lambda: True,
    "contains": _contains,
    "endswith": lambda a, b: _text(a).lower().endswith(_text(b).lower()),
    "format": _format,
    "fromjson": _from_json,
    "startswith": lambda a, b: _text(a).lower().startswith(_text(b).lower()),
}
# The functions that return a boolean, so an unknown argument gives true or false.
TESTS = frozenset(
    {"cancelled", "contains", "endswith", "failure", "startswith", "success"}
)

_TOKEN = re.compile(
    r"\s*(?:(?P<string>'(?:[^']|'')*')|(?P<number>\d+(?:\.\d+)?)"
    r"|(?P<op>==|!=|<=|>=|&&|\|\||[!<>()\[\],.*])|(?P<name>[A-Za-z_][\w-]*))"
)

Node = tuple[Any, ...]


class _Parser:
    """Parses a GitHub Actions expression into a tree of tuples."""

    def __init__(self, text: str) -> None:
        self.tokens: list[tuple[str, str]] = []
        position = 0
        text = text.rstrip()
        while position < len(text):
            match = _TOKEN.match(text, position)
            if match is None or match.end() == position:
                raise ExpressionError(f"cannot parse {text!r} at {position}")
            kind = match.lastgroup
            assert kind is not None
            self.tokens.append((kind, match.group(kind)))
            position = match.end()
        self.position = 0

    def parse(self) -> Node:
        node = self._or()
        if self.position != len(self.tokens):
            raise ExpressionError(f"unexpected {self.tokens[self.position][1]!r}")
        return node

    def _peek(self) -> str | None:
        """Returns the next token when it is an operator."""
        if self.position < len(self.tokens) and self.tokens[self.position][0] == "op":
            return self.tokens[self.position][1]
        return None

    def _take(self, expected: str | None = None) -> tuple[str, str]:
        if self.position >= len(self.tokens):
            raise ExpressionError("unexpected end of expression")
        token = self.tokens[self.position]
        if expected is not None and token[1] != expected:
            raise ExpressionError(f"expected {expected!r}, got {token[1]!r}")
        self.position += 1
        return token

    def _or(self) -> Node:
        node = self._and()
        while self._peek() == "||":
            self._take()
            node = ("or", node, self._and())
        return node

    def _and(self) -> Node:
        node = self._compare()
        while self._peek() == "&&":
            self._take()
            node = ("and", node, self._compare())
        return node

    def _compare(self) -> Node:
        node = self._unary()
        while self._peek() in ("==", "!=", "<", "<=", ">", ">="):
            operator = self._take()[1]
            node = ("compare", operator, node, self._unary())
        return node

    def _unary(self) -> Node:
        if self._peek() == "!":
            self._take()
            return ("not", self._unary())
        return self._postfix()

    def _postfix(self) -> Node:
        node = self._primary()
        while self._peek() in (".", "["):
            if self._take()[1] == ".":
                node = ("get", node, ("literal", self._take()[1]))
            else:
                node = ("get", node, self._or())
                self._take("]")
        return node

    def _primary(self) -> Node:
        kind, text = self._take()
        if kind == "string":
            return ("literal", text[1:-1].replace("''", "'"))
        if kind == "number":
            return ("literal", float(text))
        if text == "(":
            node = self._or()
            self._take(")")
            return node
        if kind != "name":
            raise ExpressionError(f"unexpected {text!r}")
        if text in ("true", "false"):
            return ("literal", text == "true")
        if text == "null":
            return ("literal", None)
        if self._peek() != "(":
            return ("context", text)
        self._take()
        args: list[Node] = []
        if self._peek() != ")":
            args.append(self._or())
            while self._peek() == ",":
                self._take()
                args.append(self._or())
        self._take(")")
        return ("call", text.lower(), args)


def _unique(values: Iterable[Any]) -> list[Any]:
    out: list[Any] = []
    for value in values:
        if not any(value is seen or _same(value, seen) for seen in out):
            out.append(value)
    return out


def _same(a: Any, b: Any) -> bool:
    if a is UNKNOWN or b is UNKNOWN:
        return False
    return type(a) is type(b) and not isinstance(a, (dict, list)) and bool(a == b)


def _evaluate(node: Node, context: Context) -> list[Any]:
    kind = node[0]
    if kind == "literal":
        return [node[1]]
    if kind == "context":
        return _get(context, node[1])
    if kind == "get":
        return _unique(
            found
            for value in _evaluate(node[1], context)
            for key in _evaluate(node[2], context)
            for found in _get(value, key)
        )
    if kind == "not":
        out: list[Any] = []
        for value in _evaluate(node[1], context):
            truth = _truth(value)
            out.extend([True, False] if truth is None else [not truth])
        return _unique(out)
    if kind in ("and", "or"):
        out = []
        right: list[Any] | None = None
        for value in _evaluate(node[1], context):
            truth = _truth(value)
            # a && b is a when a is false, and a || b is a when a is true.
            if truth is None or truth == (kind == "or"):
                out.append(value)
            if truth is None or truth != (kind == "or"):
                if right is None:
                    right = _evaluate(node[2], context)
                out.extend(right)
        return _unique(out)
    if kind == "compare":
        out = []
        for a in _evaluate(node[2], context):
            for b in _evaluate(node[3], context):
                out.extend(_compare(node[1], a, b))
        return _unique(out)
    name, args = node[1], node[2]
    function = FUNCTIONS.get(name)
    out = []
    for values in itertools.product(*(_evaluate(arg, context) for arg in args)):
        if function is None or any(value is UNKNOWN for value in values):
            out.extend([True, False] if name in TESTS else [UNKNOWN])
        else:
            out.append(function(*values))
    return _unique(out)


def _compare(operator: str, a: Any, b: Any) -> list[bool]:
    if a is UNKNOWN or b is UNKNOWN:
        return [True, False]
    if operator == "==":
        return [_equal(a, b)]
    if operator == "!=":
        return [not _equal(a, b)]
    x, y = _number(a), _number(b)
    return [
        {"<": x < y, "<=": x <= y, ">": x > y, ">=": x >= y}[operator],
    ]


_INTERPOLATION = re.compile(r"\$\{\{(.*?)\}\}", re.DOTALL)


def evaluate(expression: str, context: Context) -> list[Any]:
    """Returns each value that an expression without ${{ }} can have."""
    return _evaluate(_Parser(expression).parse(), context)


def field(value: Any, context: Context) -> list[Any]:
    """Returns each value that a workflow field can have after interpolation."""
    if isinstance(value, list):
        return [
            list(values)
            for values in itertools.product(*(field(item, context) for item in value))
        ]
    if not isinstance(value, str):
        return [value]
    whole = _INTERPOLATION.fullmatch(value.strip())
    if whole is not None:
        return evaluate(whole.group(1), context)
    parts = _INTERPOLATION.split(value)
    if len(parts) == 1:
        return [value]
    options = [
        [part] if i % 2 == 0 else evaluate(part, context)
        for i, part in enumerate(parts)
    ]
    return _unique(
        UNKNOWN
        if any(part is UNKNOWN for part in combination)
        else "".join(_text(part) for part in combination)
        for combination in itertools.product(*options)
    )


def condition(value: Any, context: Context) -> list[Any]:
    """Returns each value that a job's if can have."""
    if isinstance(value, str) and "${{" not in value:
        return evaluate(value, context)
    return field(value, context)


def is_hosted(runner: Any) -> bool:
    """Returns whether a runs-on value names only GitHub-hosted runners."""
    if isinstance(runner, str):
        return HOSTED.fullmatch(runner) is not None
    if isinstance(runner, list):
        return bool(runner) and all(is_hosted(label) for label in runner)
    return False


def _triggers(workflow: dict[Any, Any]) -> set[str]:
    on = workflow.get("on", workflow.get(True))
    if isinstance(on, str):
        return {on}
    return set(on or [])


def _github(event: str) -> Context:
    repo = Context({"full_name": FORK, "fork": True}, open=True)
    head = Context({"repo": repo}, open=True)
    event_payload: dict[str, Any] = {}
    if event != "workflow_run":
        event_payload["pull_request"] = Context({"head": head}, open=True)
    return Context(
        {
            "event": Context(event_payload, open=True),
            "event_name": event,
            "repository": REPOSITORY,
        },
        open=True,
    )


def _axis(values: Any, context: Context) -> list[Any]:
    """Returns each value of a matrix key, which an expression can give as a list."""
    if isinstance(values, list):
        return [value for item in values for value in field(item, context)]
    out: list[Any] = []
    for value in field(values, context):
        out.extend(value if isinstance(value, list) else [UNKNOWN])
    return out


def _matrices(job: dict[str, Any], context: Context) -> list[Context]:
    """Returns each matrix a job can run with. Excludes are ignored, so the list can
    hold more than the job runs."""
    matrix = (job.get("strategy") or {}).get("matrix")
    if matrix is None:
        return [Context(open=False)]
    if isinstance(matrix, str):
        values = field(matrix, context)
        if any(not isinstance(value, dict) for value in values):
            return [Context(open=True)]
        return [
            m
            for value in values
            for m in _matrices({"strategy": {"matrix": value}}, context)
        ]
    axes = {
        key: _axis(values, context)
        for key, values in matrix.items()
        if key not in ("include", "exclude")
    }
    combinations = [
        dict(zip(axes, values, strict=True))
        for values in itertools.product(*axes.values())
    ]
    include = matrix.get("include") or []
    if not isinstance(include, list):
        return [Context(open=True)]
    entries = [
        dict(zip(entry, values, strict=True))
        for entry in include
        for values in itertools.product(*(field(v, context) for v in entry.values()))
    ]
    if entries and not axes:
        combinations = []
    combinations += entries + [{**c, **e} for c in combinations for e in entries]
    return [Context(c, open=False) for c in combinations]


def _inputs(
    workflow: dict[Any, Any], values: dict[str, Any], context: Context
) -> Context:
    """Returns the inputs context of a called workflow."""
    on = workflow.get("on", workflow.get(True))
    call = on.get("workflow_call") if isinstance(on, dict) else None
    declared = (call or {}).get("inputs") or {}
    defaults = {"boolean": False, "number": 0, "string": ""}
    inputs = Context(open=False)
    for name, spec in declared.items():
        spec = spec or {}
        default = spec.get("default", defaults.get(str(spec.get("type"))))
        inputs[name] = Choice(field(values.get(name, default), context))
    return inputs


def _check(
    workflows: dict[str, dict[Any, Any]],
    name: str,
    github: Context,
    inputs: Context,
    path: str,
    found: list[str],
    stack: tuple[str, ...] = (),
) -> None:
    stack = (*stack, name)
    for job_id, job in (workflows[name].get("jobs") or {}).items():
        unknown = Context(open=True)
        context = Context(
            {
                "github": github,
                "inputs": inputs,
                "matrix": unknown,
                "needs": unknown,
                "secrets": unknown,
                "vars": unknown,
            },
            open=True,
        )
        if "if" in job and not any(
            _truth(value) is not False for value in condition(job["if"], context)
        ):
            continue
        where = f"{path}: {job_id}"
        uses = job.get("uses")
        if uses is not None:
            callee = uses.removeprefix(LOCAL_CALL)
            if callee == uses or callee not in workflows:
                found.append(f"{where} calls {uses}, which the check cannot read")
            elif callee not in stack:
                called = _inputs(workflows[callee], job.get("with") or {}, context)
                call = f"{where} > {callee}"
                _check(workflows, callee, github, called, call, found, stack)
            continue
        runners: list[Any] = []
        for matrix in _matrices(job, context):
            context["matrix"] = matrix
            runners.extend(field(job.get("runs-on"), context))
        found.extend(
            f"{where} can run on {runner!r}"
            for runner in _unique(runners)
            if not is_hosted(runner)
        )


def violations(directory: Path = WORKFLOWS) -> list[str]:
    """Returns each job that a fork's pull request can start on a runner that is not
    GitHub-hosted, as the call path to the job and the runner."""
    workflows = {
        path.name: yaml.safe_load(path.read_text())
        for path in sorted(directory.glob("*.y*ml"))
    }
    found: list[str] = []
    for name, workflow in workflows.items():
        for event in sorted(_triggers(workflow) & FORK_EVENTS):
            _check(workflows, name, _github(event), Context(open=False), name, found)
    return found


def main(argv: list[str]) -> None:
    found = violations(Path(argv[1]) if len(argv) > 1 else WORKFLOWS)
    for line in found:
        print(line)
    sys.exit(1 if found else 0)


if __name__ == "__main__":
    main(sys.argv)
