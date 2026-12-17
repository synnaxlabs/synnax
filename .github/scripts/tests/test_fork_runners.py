#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path
from typing import Any

import pytest

from fork_runners import (
    UNKNOWN,
    Context,
    ExpressionError,
    condition,
    evaluate,
    field,
    is_hosted,
    main,
    violations,
)

FORK_IF = """\
    if: >-
      github.event_name != 'pull_request' ||
      github.event.pull_request.head.repo.full_name == github.repository
"""
FORK_PICK = """\
    runs-on: >-
      ${{ github.event_name == 'pull_request' &&
      github.event.pull_request.head.repo.full_name != github.repository &&
      'ubuntu-latest' || inputs.runner }}
"""
CALLEE = """\
on:
  workflow_call:
    inputs:
      runner:
        type: string
        default: ubuntu-latest
jobs:
  build:
{runs_on}"""


def write(directory: Path, workflows: dict[str, str]) -> Path:
    for name, text in workflows.items():
        (directory / name).write_text(text)
    return directory


def context(**values: Any) -> Context:
    return Context(values, open=True)


class TestEvaluate:
    """Tests for evaluating an expression to each value it can have."""

    def test_should_pick_the_label_after_a_true_and(self) -> None:
        assert evaluate("x == 'a' && 'hosted' || 'bot'", context(x="A")) == ["hosted"]

    def test_should_pick_the_label_after_a_false_or(self) -> None:
        assert evaluate("x == 'a' && 'hosted' || 'bot'", context(x="b")) == ["bot"]

    def test_should_give_both_labels_for_an_unknown_test(self) -> None:
        assert evaluate("x == 'a' && 'hosted' || 'bot'", context()) == [
            "hosted",
            "bot",
        ]

    def test_should_keep_an_unknown_value_that_an_or_can_return(self) -> None:
        assert evaluate("x || 'bot'", context()) == [UNKNOWN, "bot"]

    def test_should_read_null_for_a_missing_key_of_a_closed_context(self) -> None:
        assert evaluate("inputs.full", context(inputs=Context(open=False))) == [None]

    def test_should_compare_null_and_true_as_numbers(self) -> None:
        assert evaluate("x == true", Context(open=False)) == [False]

    def test_should_compare_numbers(self) -> None:
        assert evaluate("2 < 3 && 3 >= 3 && !(2 > 3) && 2 <= 1", context()) == [False]

    def test_should_negate_an_unknown_value_to_either_boolean(self) -> None:
        assert evaluate("!x", context()) == [True, False]

    def test_should_format_and_parse_json(self) -> None:
        expression = 'fromJSON(format(\'["self-hosted", "{0}"]\', x))'
        assert evaluate(expression, context(x="bot")) == [["self-hosted", "bot"]]

    def test_should_read_a_list_element_and_a_bracketed_key(self) -> None:
        assert evaluate('fromJSON(\'["a", "b"]\')[1]', context()) == ["b"]
        assert evaluate("x['y']", context(x={"y": "z"})) == ["z"]

    def test_should_test_whether_a_list_contains_a_value(self) -> None:
        assert evaluate("contains(fromJSON('[\"a\"]'), 'A')", context()) == [True]

    def test_should_give_either_boolean_for_a_test_of_an_unknown_value(self) -> None:
        assert evaluate("startsWith(x, 'a')", context()) == [True, False]

    def test_should_read_unknown_for_an_unknown_function(self) -> None:
        assert evaluate("hashFiles('a')", context()) == [UNKNOWN]

    def test_should_read_empty_strings_and_zero_as_false(self) -> None:
        assert evaluate("'' || 0 || 'x'", context()) == ["x"]

    def test_should_compare_a_string_and_a_number_as_numbers(self) -> None:
        assert evaluate("'1' == 1 && ' ' == 0 && 'a' != 1", context()) == [True]

    def test_should_compare_objects_by_identity(self) -> None:
        assert evaluate("x == y", context(x={}, y={})) == [False]

    def test_should_read_a_key_of_each_element_of_a_list(self) -> None:
        expression = 'fromJSON(\'[{"a": "b"}, {"a": null}]\').*.a'
        assert evaluate(expression, context()) == [["b", None]]

    def test_should_read_the_values_of_an_object(self) -> None:
        assert evaluate("x.*", context(x={"a": 1})) == [[1]]

    def test_should_read_unknown_for_a_key_of_a_list_of_unknowns(self) -> None:
        assert evaluate("fromJSON('[\"a\"]').b", context()) == [[None]]
        assert evaluate("x.b", context(x=[Context(open=True)])) == [UNKNOWN]

    def test_should_read_null_for_a_key_of_a_string(self) -> None:
        assert evaluate("'a'.b", context()) == [None]

    def test_should_read_unknown_for_bad_json_or_a_bad_template(self) -> None:
        assert evaluate("fromJSON('{')", context()) == [UNKNOWN]
        assert evaluate("fromJSON(1)", context()) == [UNKNOWN]
        assert evaluate("format(1)", context()) == [UNKNOWN]

    def test_should_text_a_list_as_json(self) -> None:
        assert evaluate("format('{0}', x)", context(x=["a"])) == ['["a"]']

    def test_should_read_an_operator_in_a_string_as_text(self) -> None:
        assert evaluate("'||' == '||'", context()) == [True]

    def test_should_unquote_a_string(self) -> None:
        assert evaluate("'it''s'", context()) == ["it's"]

    @pytest.mark.parametrize(
        "expression", ["a ==", "(a", "a b", "a @ b", "a(b c)", "==", "x[1"]
    )
    def test_should_reject_a_malformed_expression(self, expression: str) -> None:
        with pytest.raises(ExpressionError):
            evaluate(expression, context())


class TestField:
    """Tests for interpolating a workflow field."""

    def test_should_keep_a_field_without_an_expression(self) -> None:
        assert field("ubuntu-latest", context()) == ["ubuntu-latest"]

    def test_should_keep_the_type_of_a_whole_expression(self) -> None:
        assert field("${{ 1 == 1 }}", context()) == [True]

    def test_should_join_the_parts_of_a_string(self) -> None:
        assert field("a-${{ x }}-${{ y }}", context(x=1.0, y=False)) == ["a-1-false"]

    def test_should_join_two_expressions_that_fill_the_string(self) -> None:
        assert field("${{ x }}/${{ y }}", context(x="a", y="b")) == ["a/b"]

    def test_should_read_unknown_for_a_string_with_an_unknown_part(self) -> None:
        assert field("a-${{ x }}", context()) == [UNKNOWN]

    def test_should_interpolate_each_element_of_a_list(self) -> None:
        assert field(["self-hosted", "${{ x }}"], context(x="bot")) == [
            ["self-hosted", "bot"]
        ]

    def test_should_read_a_condition_with_or_without_braces(self) -> None:
        assert condition("x == 'a'", context(x="a")) == [True]
        assert condition("${{ x == 'a' }}", context(x="b")) == [False]


class TestIsHosted:
    """Tests for recognizing the labels of GitHub-hosted runners."""

    @pytest.mark.parametrize(
        "runner",
        [
            "ubuntu-latest",
            "ubuntu-24.04",
            "ubuntu-24.04-arm",
            "windows-latest",
            "windows-2025",
            "windows-11-arm",
            "macos-latest",
            "macos-15-intel",
            ["ubuntu-latest"],
        ],
    )
    def test_should_accept_a_hosted_label(self, runner: Any) -> None:
        assert is_hosted(runner)

    @pytest.mark.parametrize(
        "runner",
        [
            "ubuntu-build-bot",
            "self-hosted",
            ["self-hosted", "control"],
            [],
            {"group": "bots"},
            UNKNOWN,
            None,
        ],
    )
    def test_should_reject_any_other_runner(self, runner: Any) -> None:
        assert not is_hosted(runner)


class TestViolations:
    """Tests for finding the jobs that a fork's pull request can start on a
    self-hosted runner."""

    def test_should_report_a_self_hosted_job(self, tmp_path: Path) -> None:
        text = "on: pull_request\njobs:\n  a:\n    runs-on: ubuntu-build-bot\n"
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on 'ubuntu-build-bot'"]

    def test_should_skip_a_job_that_a_fork_skips(self, tmp_path: Path) -> None:
        text = "on: [pull_request]\njobs:\n  a:\n" + FORK_IF
        write(tmp_path, {"a.yaml": text + "    runs-on: ubuntu-build-bot\n"})
        assert violations(tmp_path) == []

    def test_should_skip_a_workflow_that_no_fork_starts(self, tmp_path: Path) -> None:
        text = "on:\n  push:\njobs:\n  a:\n    runs-on: [self-hosted, control]\n"
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == []

    def test_should_report_a_guard_that_reads_the_wrong_event(
        self, tmp_path: Path
    ) -> None:
        text = "on: pull_request_target\njobs:\n  a:\n" + FORK_IF
        write(tmp_path, {"a.yaml": text + "    runs-on: ubuntu-build-bot\n"})
        assert violations(tmp_path) == ["a.yaml: a can run on 'ubuntu-build-bot'"]

    def test_should_report_an_input_runner_of_a_called_workflow(
        self, tmp_path: Path
    ) -> None:
        caller = """\
on: pull_request
jobs:
  call:
    uses: ./.github/workflows/b.yaml
    with:
      runner: ubuntu-build-bot
"""
        callee = CALLEE.format(runs_on="    runs-on: ${{ inputs.runner }}\n")
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == [
            "a.yaml: call > b.yaml: build can run on 'ubuntu-build-bot'"
        ]

    def test_should_accept_a_hosted_pick_for_a_fork(self, tmp_path: Path) -> None:
        caller = """\
on: pull_request
jobs:
  call:
    uses: ./.github/workflows/b.yaml
    with:
      runner: ubuntu-build-bot
"""
        callee = CALLEE.format(runs_on=FORK_PICK)
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == []

    def test_should_accept_a_bot_that_only_a_merge_group_picks(
        self, tmp_path: Path
    ) -> None:
        caller = """\
on: [pull_request, merge_group]
jobs:
  call:
    uses: ./.github/workflows/b.yaml
    with:
      runner: >-
        ${{ github.event_name == 'merge_group' && 'ubuntu-build-bot' ||
        'ubuntu-latest' }}
"""
        callee = CALLEE.format(runs_on="    runs-on: ${{ inputs.runner }}\n")
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == []

    def test_should_use_the_default_of_an_input_the_caller_omits(
        self, tmp_path: Path
    ) -> None:
        caller = (
            "on: pull_request\njobs:\n  call:\n    uses: ./.github/workflows/b.yaml\n"
        )
        callee = CALLEE.format(runs_on="    runs-on: ${{ inputs.runner }}\n")
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == []

    def test_should_skip_a_call_that_the_caller_skips(self, tmp_path: Path) -> None:
        caller = """\
on: pull_request
jobs:
  call:
    if: inputs.full
    uses: ./.github/workflows/b.yaml
"""
        callee = "on: workflow_call\njobs:\n  a:\n    runs-on: ubuntu-build-bot\n"
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == []

    def test_should_report_a_bot_that_a_matrix_lists(self, tmp_path: Path) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix:
        os: [ubuntu-latest, windows-build-bot]
        shard: [1, 2]
        exclude:
          - os: windows-build-bot
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on 'windows-build-bot'"]

    def test_should_report_a_bot_that_a_matrix_include_adds(
        self, tmp_path: Path
    ) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix:
        include:
          - os: ubuntu-latest
          - os: macos-build-bot
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on 'macos-build-bot'"]

    def test_should_read_a_matrix_key_that_an_expression_lists(
        self, tmp_path: Path
    ) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix:
        os: ${{ fromJSON('["ubuntu-latest", "ubuntu-cpp-bot"]') }}
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on 'ubuntu-cpp-bot'"]

    def test_should_read_a_matrix_that_an_expression_gives(
        self, tmp_path: Path
    ) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix: >-
        ${{ fromJSON('{"os": ["ubuntu-latest", "ubuntu-build-bot"]}') }}
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on 'ubuntu-build-bot'"]

    def test_should_report_a_runner_from_an_unknown_include(
        self, tmp_path: Path
    ) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix:
        include: ${{ fromJSON(needs.plan.outputs.include) }}
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on an unknown value"]

    def test_should_report_a_runner_from_an_unknown_matrix(
        self, tmp_path: Path
    ) -> None:
        text = """\
on: pull_request
jobs:
  a:
    strategy:
      matrix: ${{ fromJSON(needs.plan.outputs.matrix) }}
    runs-on: ${{ matrix.os }}
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: a can run on an unknown value"]

    def test_should_report_a_bot_that_replaces_a_hosted_matrix_label(
        self, tmp_path: Path
    ) -> None:
        caller = """\
on: pull_request
jobs:
  call:
    uses: ./.github/workflows/b.yaml
    with:
      ubuntu_runner: ubuntu-build-bot
"""
        callee = """\
on:
  workflow_call:
    inputs:
      ubuntu_runner:
        type: string
        default: ubuntu-latest
jobs:
  test:
    strategy:
      matrix:
        os: [macos-latest, ubuntu-latest]
    runs-on: >-
      ${{ matrix.os == 'ubuntu-latest' && inputs.ubuntu_runner || matrix.os }}
"""
        write(tmp_path, {"a.yaml": caller, "b.yaml": callee})
        assert violations(tmp_path) == [
            "a.yaml: call > b.yaml: test can run on 'ubuntu-build-bot'"
        ]

    def test_should_report_a_workflow_from_outside_the_repository(
        self, tmp_path: Path
    ) -> None:
        uses = "org/repo/.github/workflows/x.yaml@v1"
        text = f"on: pull_request\njobs:\n  a:\n    uses: {uses}\n"
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == [
            "a.yaml: a calls org/repo/.github/workflows/x.yaml@v1, which the check "
            "cannot read"
        ]

    def test_should_follow_a_call_cycle_once(self, tmp_path: Path) -> None:
        text = """\
on: [pull_request, workflow_call]
jobs:
  again:
    uses: ./.github/workflows/a.yaml
  bot:
    runs-on: ubuntu-build-bot
"""
        write(tmp_path, {"a.yaml": text})
        assert violations(tmp_path) == ["a.yaml: bot can run on 'ubuntu-build-bot'"]

    def test_should_find_no_fork_job_on_a_self_hosted_runner_in_the_repository(
        self,
    ) -> None:
        assert violations() == []


class TestMain:
    """Tests for the command line."""

    def test_should_print_each_job_and_exit_with_1(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        write(tmp_path, {"a.yaml": "on: pull_request\njobs:\n  a:\n    runs-on: x\n"})
        with pytest.raises(SystemExit) as exit:
            main(["fork_runners.py", str(tmp_path)])
        assert exit.value.code == 1
        assert capsys.readouterr().out == "a.yaml: a can run on 'x'\n"

    def test_should_exit_with_0_when_it_finds_no_job(self, tmp_path: Path) -> None:
        write(tmp_path, {"a.yaml": "on: push\njobs:\n  a:\n    runs-on: x\n"})
        with pytest.raises(SystemExit) as exit:
            main(["fork_runners.py", str(tmp_path)])
        assert exit.value.code == 0
