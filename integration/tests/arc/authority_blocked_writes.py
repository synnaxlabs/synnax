#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

import synnax as sy
from framework.utils import create_virtual_channel
from tests.arc.arc import ArcCase

HOLDER = "Blocked writes holder"
BLOCKED_CMD = "blocked_writes_cmd"
ABOVE_CMD = "blocked_writes_above_cmd"

# The program runs below the holder. It writes once, so the warning must clear with no
# further write.
BLOCKED_SOURCE = f"""
authority 100

start_blocked_cmd => main()

sequence main() {{
    stage write {{
        1 -> {BLOCKED_CMD}
    }}
}}
"""

# The program runs above the holder.
ABOVE_SOURCE = f"""
authority 200

start_above_cmd => main()

sequence main() {{
    stage write {{
        1 -> {ABOVE_CMD}
    }}
}}
"""


def blocked_description(channel: str, authority: int) -> str:
    return (
        f"{HOLDER} controls {channel}[{authority}]. Release these channels or raise "
        "the authority of the task."
    )


class AuthorityBlockedWrites(ArcCase):
    """Test that an Arc task warns while a writer above it blocks its writes, clears
    the warning when that writer releases, warns again when a writer above it takes
    control with no write from the task, and does not warn when it opens above a lower
    holder. The text must be the same on every runtime."""

    arc_source = BLOCKED_SOURCE
    arc_name_prefix = "ArcBlockedWrites"
    start_cmd_channel = "start_blocked_cmd"
    subscribe_channels = [ABOVE_CMD]
    collect_task_status = True

    def setup(self) -> None:
        self._holders: list[sy.Writer] = []
        for name in (BLOCKED_CMD, ABOVE_CMD, "start_above_cmd"):
            create_virtual_channel(self.client, name, data_type=sy.DataType.UINT8)
        super().setup()
        self.set_manual_timeout(90)

    def run(self) -> None:
        # The holder must control the channel before the Arc opens its writer.
        self._open_holder(BLOCKED_CMD, authority=150)
        super().run()

    def verify_sequence_execution(self) -> None:
        self._verify_blocked_until_release()
        self._verify_taken_while_running()
        self._verify_above_holder()

    def _verify_blocked_until_release(self) -> None:
        key = self.task_key(self.arc_name)
        self.log("Waiting for the blocked writes warning...")
        self._verify_blocked(key, blocked_description(BLOCKED_CMD, 150))

        self.log("Releasing the holder, the warning must clear...")
        self._close_holders()
        self._wait_for_status(
            key,
            lambda s: (
                s.variant == "success" and s.details is not None and s.details.running
            ),
            "a running success status",
        )

    def _verify_taken_while_running(self) -> None:
        key = self.task_key(self.arc_name)
        self.log("A holder above the task takes control, the warning must show...")
        self._open_holder(BLOCKED_CMD, authority=200)
        self._verify_blocked(key, blocked_description(BLOCKED_CMD, 200))
        self._close_holders()

    def _verify_blocked(self, key: sy.task.Key, description: str) -> None:
        status = self._wait_for_status(
            key,
            lambda s: s.message == "Writes blocked" and s.description == description,
            f"Writes blocked: {description}",
        )
        if status.variant != "warning":
            self.fail(f"blocked writes status has variant {status.variant}")
        if status.details is None or not status.details.running:
            self.fail("task does not run while its writes are blocked")

    def _verify_above_holder(self) -> None:
        self._open_holder(ABOVE_CMD)
        name = self.load_arc(
            ABOVE_SOURCE, name_prefix="ArcAboveHolder", trigger="start_above_cmd"
        )
        key = self.task_key(name)
        self.log("Waiting for the Arc write to go through...")
        self.wait_for_eq(ABOVE_CMD, 1)
        if self.wait_for_task_status(key, "Writes blocked", timeout=2.0):
            self.fail("task above the holder showed the blocked writes warning")

    def _open_holder(self, channel: str, authority: int = 100) -> None:
        self._holders.append(
            self.client.open_writer(
                sy.Timestamp.now(), [channel], authorities=authority, name=HOLDER
            )
        )

    def _close_holders(self) -> None:
        while self._holders:
            self._holders.pop().close()

    def _wait_for_status(
        self,
        key: sy.task.Key,
        matches: Callable[[sy.task.Status], bool],
        label: str,
    ) -> sy.task.Status:
        last: sy.task.Status | None = None

        def reached() -> sy.task.Status | None:
            nonlocal last
            last = self.client.tasks.retrieve(key, include_status=True).status
            return last if last is not None and matches(last) else None

        status = sy.poll(reached, timeout=10 * sy.TimeSpan.SECOND, interval=0.1)
        if status is None:
            self.fail(f"task status never showed {label}, last: {last}")
        return status

    def teardown(self) -> None:
        with self._try_to("close holders"):
            self._close_holders()
        super().teardown()
