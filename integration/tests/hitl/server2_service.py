#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Linux Driver on server-2, installed as its systemd service."""

from tests.hitl.server2_case import Server2
from tests.hitl.service_case import ServiceCase, ServiceDriver


class _Server2Service(ServiceDriver, Server2):
    def mark_log(self) -> str:
        return self.ssh("date +%s").strip()

    def log_command(self, mark: str) -> str:
        return (
            f"journalctl -u synnax-driver --no-pager -o short-precise --since @{mark}"
        )


class Server2ServiceCrash(ServiceCase[_Server2Service]):
    """Kills the Driver of the systemd service on server-2."""

    machine = _Server2Service
