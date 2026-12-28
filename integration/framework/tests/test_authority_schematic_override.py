#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from types import SimpleNamespace

import pytest

from framework.models import STATUS
from tests.arc.authority_schematic_override import AuthoritySchematicOverride


class Schematic:
    def release_control(self) -> None:
        raise RuntimeError("the page closed")


class SimDAQ:
    def __init__(self) -> None:
        self.stopped = False

    def stop(self) -> None:
        self.stopped = True


class TestAuthoritySchematicOverrideTeardown:
    def test_should_stop_the_simulator_when_the_release_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        case = AuthoritySchematicOverride.__new__(AuthoritySchematicOverride)
        sim_daq = SimDAQ()
        for name, value in {
            "_schematic": Schematic(),
            "_schematic_controlled": True,
            "sim_daq": sim_daq,
            "_arcs": [],
            "_modules": [],
            "_directories": [],
            "_cleanup_pages": [],
            "_cleanup_enumerations": [],
            "proxies": [],
            "_project": None,
            "_error_message": None,
            "_status": STATUS.RUNNING,
            "client": SimpleNamespace(),
            "end_cmd_channel": None,
        }.items():
            monkeypatch.setattr(case, name, value, raising=False)
        monkeypatch.setattr(case, "log", lambda _: None)
        case.teardown()
        assert sim_daq.stopped
        assert case._status == STATUS.FAILED
        assert (
            case._error_message
            == "Failed to release schematic control: the page closed"
        )
        assert "release schematic control" in case._error_message
