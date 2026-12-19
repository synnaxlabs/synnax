#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
import synnax as sy

import scaler_check
from scaler import BEAT_WINDOW, SCALER_ENABLED
from scaler_check import LIMIT, LOOKBACK, check

NOW = sy.TimeStamp(1_800_000_000 * sy.TimeSpan.SECOND)
BEAT = 5 * sy.TimeSpan.SECOND


class Read:
    """Stands in for a read: the scaler states and their times."""

    def __init__(self, found: list[tuple[sy.TimeStamp, bool]]) -> None:
        self.found = found

    def get(self, key: str | int) -> list[object]:
        assert key == SCALER_ENABLED
        return [on for _, on in self.found]

    def time(self, key: str | int) -> list[object]:
        assert key == SCALER_ENABLED
        return [t for t, _ in self.found]


class Core:
    """Stands in for the Core: holds the scaler beats and reads those in a range."""

    def __init__(self, beats: list[tuple[sy.TimeStamp, bool]]) -> None:
        self.beats = beats
        self.closed = False

    def read(self, tr: sy.TimeRange, channels: list[str]) -> Read:
        assert channels == [SCALER_ENABLED]
        return Read([(t, on) for t, on in self.beats if tr.start <= t <= tr.end])

    def close(self) -> None:
        self.closed = True


def beats(*spans: tuple[sy.TimeSpan, bool]) -> list[tuple[sy.TimeStamp, bool]]:
    """A beat every BEAT, for each span of the given length and state in order, with
    the last span ending at NOW."""
    out: list[tuple[sy.TimeStamp, bool]] = []
    t = NOW - sy.TimeSpan(sum(int(length) for length, _ in spans))
    for length, on in spans:
        end = t + length
        while t < end:
            out.append((t, on))
            t += BEAT
    out.append((NOW, spans[-1][1]))
    return out


class TestCheck:
    """Tests for judging how long the scaler has been off."""

    def test_should_pass_a_scaler_that_is_on(self) -> None:
        core = Core(beats((2 * sy.TimeSpan.HOUR, True)))
        assert check(core, now=NOW) == (True, "scaler on")

    def test_should_pass_a_scaler_off_for_less_than_the_limit(self) -> None:
        core = Core(beats((sy.TimeSpan.HOUR, True), (10 * sy.TimeSpan.MINUTE, False)))
        passed, line = check(core, now=NOW)
        assert passed
        assert line.startswith("scaler off for 10m, since ")

    def test_should_fail_a_scaler_off_for_more_than_the_limit(self) -> None:
        off = LIMIT + 2 * sy.TimeSpan.MINUTE
        core = Core(beats((sy.TimeSpan.HOUR, True), (off, False)))
        passed, line = check(core, now=NOW)
        assert not passed
        assert line.startswith("scaler off for 32m, since ")
        assert line.endswith("Turn it on with runner_scaler_cmd")

    def test_should_count_from_the_last_time_the_scaler_was_on(self) -> None:
        core = Core(
            beats(
                (sy.TimeSpan.HOUR, False),
                (sy.TimeSpan.MINUTE, True),
                (5 * sy.TimeSpan.MINUTE, False),
            )
        )
        passed, line = check(core, now=NOW)
        assert passed
        assert line.startswith("scaler off for 5m, ")

    def test_should_fail_a_scaler_off_for_all_of_the_lookback(self) -> None:
        core = Core(beats((LOOKBACK + sy.TimeSpan.HOUR, False)))
        passed, line = check(core, now=NOW)
        assert not passed
        assert line.startswith("scaler off for over 1d, ")

    @pytest.mark.parametrize(
        "stored",
        [
            [],
            [(NOW - BEAT_WINDOW - sy.TimeSpan.SECOND, True)],
        ],
        ids=["no beats", "no recent beat"],
    )
    def test_should_fail_when_the_controller_beats_no_state(
        self, stored: list[tuple[sy.TimeStamp, bool]]
    ) -> None:
        passed, line = check(Core(stored), now=NOW)
        assert not passed
        assert line == f"scaler state: none in the last {BEAT_WINDOW}"


class TestMain:
    """Tests for the exit code and the printed line."""

    @pytest.mark.parametrize(
        ("off", "code"), [(sy.TimeSpan.MINUTE, 0), (sy.TimeSpan.HOUR, 1)]
    )
    def test_should_exit_with_the_verdict_and_print_the_line(
        self,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
        off: sy.TimeSpan,
        code: int,
    ) -> None:
        core = Core(beats((sy.TimeSpan.HOUR, True), (off, False)))
        monkeypatch.setattr("sys.argv", ["scaler_check.py"])
        monkeypatch.setattr(scaler_check, "parameter_store", lambda: None)
        monkeypatch.setattr(scaler_check, "connect", lambda args, store: core)
        monkeypatch.setattr(sy.TimeStamp, "now", classmethod(lambda _: NOW))
        assert scaler_check.main() == code
        assert capsys.readouterr().out.startswith("scaler off for ")
        assert core.closed
