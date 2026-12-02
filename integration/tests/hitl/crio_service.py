#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The NI Linux Real-Time Driver on the cRIO, installed as its init.d service."""

from tests.hitl.crio_case import CRIOCase
from tests.hitl.service_case import ServiceCase

_LOG = "/var/log/synnax-driver.log"


class CRIOServiceCrash(ServiceCase, CRIOCase):
    """Kills the Driver of the init.d service on the cRIO."""

    def mark_log(self) -> str:
        return self.ssh(f"stat -c %s {_LOG} 2>/dev/null || echo 0").strip()

    def log_command(self, mark: str) -> str:
        return f"tail -c +{int(mark) + 1} {_LOG}"
