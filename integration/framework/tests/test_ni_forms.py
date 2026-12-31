#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from types import SimpleNamespace
from typing import Any

import pytest

from tests.console.task.ni_analog_read_forms import NIAnalogReadForms
from tests.console.task.ni_analog_write_forms import NIAnalogWriteForms
from tests.console.task.ni_counter_read_forms import NICounterReadForms


class RecordingPage:
    """Records the name of each channel a form test adds."""

    def __init__(self) -> None:
        self.names: list[str] = []

    def add_channel(self, name: str, *args: Any, **kwargs: Any) -> None:
        self.names.append(name)


def verifiers(case: type) -> list[Callable[..., None]]:
    return [v for k, v in vars(case).items() if k.startswith("verify_")]


@pytest.mark.parametrize(
    "case", [NIAnalogReadForms, NIAnalogWriteForms, NICounterReadForms]
)
def test_should_give_each_channel_a_unique_name(case: type) -> None:
    """assert_channel finds a channel by its name, so a repeated name checks the first
    channel twice and never the second."""
    stub = SimpleNamespace(log=lambda _: None)
    page = RecordingPage()
    for verify in verifiers(case):
        verify(stub, page, device_name="dev")
    repeated = sorted({n for n in page.names if page.names.count(n) > 1})
    assert repeated == [], f"{case.__name__} repeats the channel names {repeated}"
