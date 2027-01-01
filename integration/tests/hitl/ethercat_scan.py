#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The first scan of an EtherCAT slave that the Core does not hold."""

from collections.abc import Iterator

from pydantic import ValidationError

import synnax as sy
from framework.test_case import TestCase
from tests.hitl.ethercat import RESCANNED, prepare_bus

_SCAN_TIMEOUT = 30 * sy.TimeSpan.SECOND
PASS_GAP = 2 * sy.TimeSpan.SECOND
"""The Driver scans every 5 seconds, so a status this long after its device came from a
later scan."""
_SLAVES = sy.ethercat.slave.SET_CHANNEL
_STATUSES = "sy_status_set"


class EtherCATFirstScanStatus(TestCase):
    """Deletes a 32xDO from the Core, and checks that the scan that creates it again
    also sends its status."""

    def setup(self) -> None:
        self.slave = prepare_bus(self)[RESCANNED]

    def run(self) -> None:
        created: sy.ethercat.slave.Slave | None = None
        created_at: sy.Timestamp | None = None
        # The first time each slave got the status of a pass. The Core gives a created
        # slave a pending status, so only the pass sends this one. It can come before
        # the slave.
        sent: dict[str, sy.Timestamp] = {}
        with self.client.open_streamer([_SLAVES, _STATUSES]) as streamer:
            # Each pass sends the status of every slave. No slave set comes before the
            # delete, so this is not the status that the Driver sends after one.
            old = next(
                (
                    st
                    for _, st in _statuses(
                        streamer, sy.ethercat.slave.resource_id(self.slave.key)
                    )
                ),
                None,
            )
            if old is None:
                self.fail(f"Expected the scan to send a status for slave {RESCANNED}")
            self.client.ethercat.slaves.delete([self.slave.key])
            for at, frame in _frames(streamer):
                for st in _slave_statuses(frame):
                    if st.message == old.message and st.owner is not None:
                        sent.setdefault(str(st.owner), at)
                if created is None and _SLAVES in frame:
                    created = next(
                        (s for s in _set(frame) if self._recreates(s)),
                        None,
                    )
                    created_at = at
                if created is not None and _owner(created) in sent:
                    break
        if created is None or created_at is None:
            self.fail(f"Expected the scan to create slave {RESCANNED} again")
        if (status_at := sent.get(_owner(created))) is None:
            self.fail(
                f"Expected the scan to send {old.message!r} for slave {RESCANNED}"
            )
        gap = sy.TimeSpan(abs(int(status_at) - int(created_at)))
        if gap > PASS_GAP:
            self.fail(
                f"Expected the status in the scan that created it, not {gap} later"
            )

    def _recreates(self, s: sy.ethercat.slave.Slave) -> bool:
        """Returns whether s is a new slave for the module of the deleted slave."""
        return s.key != self.slave.key and (
            s.serial,
            s.vendor_id,
            s.product_code,
        ) == (self.slave.serial, self.slave.vendor_id, self.slave.product_code)


def _set(frame: sy.Frame) -> Iterator[sy.ethercat.slave.Slave]:
    for raw in frame[_SLAVES]:
        try:
            yield sy.ethercat.slave.Slave.model_validate(raw)
        except ValidationError:
            continue


def _frames(streamer: sy.Streamer) -> Iterator[tuple[sy.Timestamp, sy.Frame]]:
    """Yields each frame with its arrival time, until _SCAN_TIMEOUT."""
    timer = sy.Timer()
    while timer.elapsed() < _SCAN_TIMEOUT:
        frame = streamer.read(timeout=1)
        if frame is not None:
            yield sy.Timestamp.now(), frame


def _owner(s: sy.ethercat.slave.Slave) -> str:
    return str(sy.ethercat.slave.resource_id(s.key))


def _slave_statuses(frame: sy.Frame) -> Iterator[sy.ethercat.slave.Status]:
    if _STATUSES not in frame:
        return
    for raw in frame[_STATUSES]:
        try:
            yield sy.ethercat.slave.Status.model_validate(raw)
        except ValidationError:
            continue


def _statuses(
    streamer: sy.Streamer, owner: sy.resource.ID
) -> Iterator[tuple[sy.Timestamp, sy.ethercat.slave.Status]]:
    for at, frame in _frames(streamer):
        for status in _slave_statuses(frame):
            if status.owner == owner:
                yield at, status
