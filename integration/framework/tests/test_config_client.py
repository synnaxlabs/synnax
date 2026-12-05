#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import sys
from collections.abc import Iterator, Mapping
from pathlib import Path

import pytest
from pydantic import JsonValue, ValidationError

from framework import config_client
from framework.target_filter import TargetFilter
from framework.test_conductor import parse_args, target_filter

GENERIC_CASE = """
from typing import Generic, TypeVar

from pydantic import BaseModel

from framework.test_case import TestCase

T = TypeVar("T")


class Box(BaseModel, Generic[T]):
    value: T


IntBox = Box[int]


class GenericCase(TestCase):
    def run(self) -> None:
        pass
"""


def named_case(name: str) -> str:
    return f"""
from framework.test_case import TestCase


class {name}(TestCase):
    def run(self) -> None:
        pass
"""


@pytest.fixture
def cases_dir(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Path]:
    monkeypatch.chdir(tmp_path)
    before = set(sys.modules)
    yield tmp_path / "tests"
    for name in set(sys.modules) - before:
        if name.startswith("tests.config_client_spec"):
            del sys.modules[name]


def write_case(cases_dir: Path, *, case: str, source: str) -> None:
    path = cases_dir / f"{case}.py"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(source)


def load(
    cases_dir: Path, *, sequence: Mapping[str, object]
) -> tuple[list[config_client.Sequence], list[config_client.TestDefinition]]:
    (cases_dir / "spec_tests.json").write_text(json.dumps({"sequences": [sequence]}))
    return config_client.ConfigClient(tests_dir=cases_dir).load(
        TargetFilter(file_filter=["spec"])
    )


class TestConfigClient:
    def test_generic_model_at_import(self, cases_dir: Path) -> None:
        """Should load a case that parametrizes a generic Pydantic model."""
        case = "config_client_spec/generic"
        write_case(cases_dir, case=case, source=GENERIC_CASE)
        loaded = config_client.ConfigClient().load_test_class(
            config_client.TestDefinition(case=case)
        )
        assert loaded.__name__ == "GenericCase"

    def test_same_file_name_in_two_directories(self, cases_dir: Path) -> None:
        """Should keep apart cases that share a file name in different directories."""
        write_case(
            cases_dir, case="config_client_spec/a/case", source=named_case("CaseA")
        )
        write_case(
            cases_dir, case="config_client_spec/b/case", source=named_case("CaseB")
        )
        client = config_client.ConfigClient()
        a = client.load_test_class(
            config_client.TestDefinition(case="config_client_spec/a/case")
        )
        b = client.load_test_class(
            config_client.TestDefinition(case="config_client_spec/b/case")
        )
        assert a.__name__ == "CaseA"
        assert b.__name__ == "CaseB"
        assert a.__module__ != b.__module__

    def test_timeout(self, cases_dir: Path) -> None:
        """Should apply the default timeout and keep a per-test timeout through
        parameter expansion."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        write_case(cases_dir, case="config_client_spec/slow", source=named_case("Slow"))
        sequence = {
            "sequence_name": "timeouts",
            "tests": [
                {"case": "config_client_spec/plain"},
                {
                    "case": "config_client_spec/slow",
                    "timeout": 12.5,
                    "parameters": {"n": [1, 2]},
                },
            ],
        }
        _, defs = load(cases_dir, sequence=sequence)
        timeouts = {str(d): d.timeout for d in defs}
        assert timeouts == {
            "config_client_spec/plain": config_client._DEFAULT_TIMEOUT,
            "config_client_spec/slow (slow_1)": 12.5,
            "config_client_spec/slow (slow_2)": 12.5,
        }

    def test_resources_of(self, cases_dir: Path) -> None:
        """Should return the resources of a case, and none for a case that cannot
        load."""
        write_case(
            cases_dir,
            case="config_client_spec/held",
            source=named_case("Held")
            + "\n    @classmethod\n    def resources(cls) -> frozenset[str]:\n"
            + '        return frozenset({"sim"})\n',
        )
        write_case(
            cases_dir, case="config_client_spec/broken", source="raise ImportError\n"
        )
        client = config_client.ConfigClient(tests_dir=cases_dir)
        held = config_client.TestDefinition(case="config_client_spec/held")
        broken = config_client.TestDefinition(case="config_client_spec/broken")
        assert client.resources_of(held) == frozenset({"sim"})
        assert client.resources_of(broken) == frozenset()

    def test_discovery_order(self, cases_dir: Path) -> None:
        """Should load the found test files in name order."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        for name in ("b", "c", "a"):
            sequence = {
                "sequence_name": name,
                "tests": [{"case": "config_client_spec/plain", "name": name}],
            }
            (cases_dir / f"{name}_tests.json").write_text(
                json.dumps({"sequences": [sequence]})
            )
        sequences, _ = config_client.ConfigClient(tests_dir=cases_dir).load(
            TargetFilter()
        )
        assert [s.name for s in sequences] == ["a", "b", "c"]

    @pytest.mark.parametrize(("isolated", "expected"), [(True, True), (None, False)])
    def test_isolated(
        self, cases_dir: Path, isolated: bool | None, expected: bool
    ) -> None:
        """Should read whether a sequence is isolated, and default to not."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        sequence: dict[str, object] = {
            "sequence_name": "timing",
            "tests": [{"case": "config_client_spec/plain"}],
        }
        if isolated is not None:
            sequence["isolated"] = isolated
        sequences, _ = load(cases_dir, sequence=sequence)
        assert [s.isolated for s in sequences] == [expected]

    @pytest.mark.parametrize(("independent", "expected"), [(True, True), (None, False)])
    def test_independent(
        self, cases_dir: Path, independent: bool | None, expected: bool
    ) -> None:
        """Should read whether a sequence is independent, and default to not."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        sequence: dict[str, object] = {
            "sequence_name": "pages",
            "tests": [{"case": "config_client_spec/plain"}],
        }
        if independent is not None:
            sequence["independent"] = independent
        sequences, _ = load(cases_dir, sequence=sequence)
        assert [s.independent for s in sequences] == [expected]

    @pytest.mark.parametrize("timeout", [None, 0, -1, "10", True, float("inf")])
    def test_invalid_timeout(self, cases_dir: Path, timeout: JsonValue) -> None:
        """Should reject a timeout that is not a finite, positive number."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        sequence = {
            "sequence_name": "timeouts",
            "tests": [{"case": "config_client_spec/plain", "timeout": timeout}],
        }
        with pytest.raises(ValueError, match="timeout"):
            load(cases_dir, sequence=sequence)

    def test_invalid_timeout_on_filtered_test(self, cases_dir: Path) -> None:
        """Should reject a file when a test its filter skips has an invalid timeout."""
        selected = "config_client_spec/selected"
        write_case(cases_dir, case=selected, source=named_case("Selected"))
        sequence = {
            "sequence_name": "timeouts",
            "tests": [
                {"case": selected},
                {"case": "config_client_spec/skipped", "timeout": 0},
            ],
        }
        (cases_dir / "spec_tests.json").write_text(
            json.dumps({"sequences": [sequence]})
        )
        target_filter = TargetFilter(
            file_filter=["spec"], sequence_filter="other", case_filter=[selected]
        )
        with pytest.raises(ValueError, match="timeout"):
            config_client.ConfigClient(tests_dir=cases_dir).load(target_filter)

    def test_sequence_filter_with_case_filter(self, cases_dir: Path) -> None:
        """Should skip the sequences that do not match the sequence filter."""
        sequences = []
        for name in ("alpha", "beta"):
            case = f"config_client_spec/selected_{name}"
            write_case(cases_dir, case=case, source=named_case(name.title()))
            sequences.append({"sequence_name": name, "tests": [{"case": case}]})
        (cases_dir / "spec_tests.json").write_text(json.dumps({"sequences": sequences}))
        target_filter = TargetFilter(
            file_filter=["spec"], sequence_filter="alpha", case_filter=["selected"]
        )
        loaded, _ = config_client.ConfigClient(tests_dir=cases_dir).load(target_filter)
        assert [s.name for s in loaded] == ["alpha"]

    @pytest.mark.parametrize(
        "target", ["spec/alpha", "spec/.../alpha", "spec/seq/alpha"]
    )
    def test_filter_narrows_target(self, cases_dir: Path, target: str) -> None:
        """Should run only the tests that match both the target and -f."""
        tests = []
        for name in ("alpha_read", "alpha_write", "beta_read"):
            case = f"config_client_spec/{name}"
            write_case(cases_dir, case=case, source=named_case(name.title()))
            tests.append({"case": case})
        (cases_dir / "spec_tests.json").write_text(
            json.dumps({"sequences": [{"sequence_name": "seq", "tests": tests}]})
        )
        _, defs = config_client.ConfigClient(tests_dir=cases_dir).load(
            target_filter(parse_args([target, "-f", "read"]))
        )
        assert [d.case for d in defs] == ["config_client_spec/alpha_read"]

    def test_filter_without_target(self, cases_dir: Path) -> None:
        """Should match -f against the case path when no target is given."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        cases_dir.joinpath("spec_tests.json").write_text(
            json.dumps(
                {
                    "sequences": [
                        {"tests": [{"case": "config_client_spec/plain"}]},
                    ]
                }
            )
        )
        loaded = target_filter(parse_args(["-f", "PLAIN"]))
        loaded.file_filter = ["spec"]
        _, defs = config_client.ConfigClient(tests_dir=cases_dir).load(loaded)
        assert [d.case for d in defs] == ["config_client_spec/plain"]

    def test_exclude(self, cases_dir: Path) -> None:
        """Should drop the tests whose case or name matches -x."""
        tests = []
        for name in ("alpha_read", "alpha_write", "alpha_slow"):
            case = f"config_client_spec/{name}"
            write_case(cases_dir, case=case, source=named_case(name.title()))
            tests.append({"case": case})
        (cases_dir / "spec_tests.json").write_text(
            json.dumps({"sequences": [{"tests": tests}]})
        )
        _, defs = config_client.ConfigClient(tests_dir=cases_dir).load(
            target_filter(parse_args(["spec", "-x", "slow,Alpha_Write"]))
        )
        assert [d.case for d in defs] == ["config_client_spec/alpha_read"]

    def test_filter_matches_nothing(self, cases_dir: Path) -> None:
        """Should name each case filter when no test matches all of them."""
        write_case(
            cases_dir, case="config_client_spec/alpha", source=named_case("Alpha")
        )
        (cases_dir / "spec_tests.json").write_text(
            json.dumps(
                {"sequences": [{"tests": [{"case": "config_client_spec/alpha"}]}]}
            )
        )
        with pytest.raises(
            ValueError,
            match=r"^No tests found matching filters: case='alpha', case='beta'$",
        ):
            config_client.ConfigClient(tests_dir=cases_dir).load(
                target_filter(parse_args(["spec/alpha", "-f", "beta"]))
            )

    def test_sequence_not_an_object(self, cases_dir: Path) -> None:
        """Should fail on a sequence entry that is not an object."""
        cases_dir.mkdir(parents=True)
        sequences = [{"sequence_name": "ok", "tests": []}, "bad"]
        (cases_dir / "spec_tests.json").write_text(json.dumps({"sequences": sequences}))
        with pytest.raises(
            ValueError,
            match=r"^Sequence 1 in test file 'spec_tests\.json' is not an object$",
        ):
            config_client.ConfigClient(tests_dir=cases_dir).load(
                TargetFilter(file_filter=["spec"])
            )

    @pytest.mark.parametrize(
        "test",
        [
            {"name": "no case"},
            {"case": "config_client_spec/plain", "parameters": [1]},
            {"case": "config_client_spec/plain", "matrix": {"n": 1}},
        ],
    )
    def test_invalid_test(self, cases_dir: Path, test: dict[str, object]) -> None:
        """Should reject a test without a case or with malformed parameters."""
        write_case(
            cases_dir, case="config_client_spec/plain", source=named_case("Plain")
        )
        with pytest.raises(ValidationError):
            load(cases_dir, sequence={"sequence_name": "bad", "tests": [test]})

    def test_invalid_pool_size(self, cases_dir: Path) -> None:
        """Should reject a pool size that is not an integer."""
        cases_dir.mkdir(parents=True)
        with pytest.raises(ValidationError, match="pool_size"):
            load(cases_dir, sequence={"sequence_name": "bad", "pool_size": "two"})
