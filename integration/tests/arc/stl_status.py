#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import NamedTuple

import synnax as sy
from framework.utils import create_virtual_channel
from tests.arc.arc import ArcCase
from tests.arc.timing import runtime

TRIG_SET = "trig_status_set"
TRIG_DUP_FUNC = "trig_dup_func"
TRIG_DUP_FLOW = "trig_dup_flow"
TRIG_SEQ = "trig_status_seq"
DUP_FUNC_KEY = "dup_func_key"
SEQ_DONE = "seq_status_done"

DUP_NAME = "duplicate_status_name"
DUP_KEYS = ("44440001", "44440002")
DUP_VARIANT: sy.status.Variant = "info"
DUP_MESSAGE = "some message"

# Each consecutive status.set step in status_seq must set its own row. SEQ_ROWS
# is (name, key); SEQ_EXPECTED maps name to the (variant, message) it sets.
SEQ_ROWS = [
    ("status_seq_a", "33330001"),
    ("status_seq_b", "33330002"),
    ("status_seq_c", "33330003"),
    ("status_seq_d", "33330004"),
]
SEQ_EXPECTED: dict[str, tuple[sy.status.Variant, str]] = {
    "status_seq_a": ("info", "seq step a"),
    "status_seq_b": ("warning", "seq step b"),
    "status_seq_c": ("error", "seq step c"),
    "status_seq_d": ("loading", "seq step d"),
}

ARC_STL_STATUS_SOURCE = """
import status

trig_status_set -> status.set(
    key_or_name="status_flow_byname",
    message="set by name (flow)",
    variant="info"
) -> flow_byname_key
trig_status_set -> status.set(
    key_or_name="11110002",
    message="set by key (flow)",
    variant="warning"
) -> flow_bykey_key

func set_func_byname() {
    func_byname_key = status.set("status_func_byname", "set by name (func)", "success")
}
trig_status_set -> set_func_byname()
func set_func_bykey() {
    func_bykey_key = status.set("22220002", "set by key (func)", "error")
}
trig_status_set -> set_func_bykey()

func set_duplicate() {
    dup_func_key = status.set("duplicate_status_name", "some message", "info")
}
trig_dup_func -> set_duplicate()
trig_dup_flow -> status.set("duplicate_status_name", "some message", "info")

sequence status_seq() {
    status.set("status_seq_a", "seq step a", "info"),
    status.set("status_seq_b", "seq step b", "warning"),
    status.set("status_seq_c", "seq step c", "error"),
    status.set("status_seq_d", "seq step d", "loading"),
    1 -> seq_status_done
}
trig_status_seq => status_seq()
"""


class Case(NamedTuple):
    """One form x resolution-mode combination over a predefined status row.

    variant and message are the values status.set writes; asserting the row
    carries them after set proves the predefined row was upserted in place.
    """

    name: str
    key: str
    variant: sy.status.Variant
    message: str
    key_channel: str


CASES: list[Case] = [
    Case(
        name="status_flow_byname",
        key="11110001",
        variant="info",
        message="set by name (flow)",
        key_channel="flow_byname_key",
    ),
    Case(
        name="status_flow_bykey",
        key="11110002",
        variant="warning",
        message="set by key (flow)",
        key_channel="flow_bykey_key",
    ),
    Case(
        name="status_func_byname",
        key="22220001",
        variant="success",
        message="set by name (func)",
        key_channel="func_byname_key",
    ),
    Case(
        name="status_func_bykey",
        key="22220002",
        variant="error",
        message="set by key (func)",
        key_channel="func_bykey_key",
    ),
]

KEY_CHANNELS = [c.key_channel for c in CASES]


class StlStatus(ArcCase):
    """Test status.set over predefined rows, by name and by key.

    A single set trigger upserts every row at once. set must return the
    predefined key and upsert in place. Covers flow and func form.
    """

    arc_source = ARC_STL_STATUS_SOURCE
    arc_name_prefix = "ArcStlStatus"
    start_cmd_channel = "start_stl_status_cmd"
    subscribe_channels = [*KEY_CHANNELS, DUP_FUNC_KEY, SEQ_DONE]
    collect_notifications = True

    def setup(self) -> None:
        create_virtual_channel(self.client, TRIG_SET, data_type=sy.DataType.UINT8)
        create_virtual_channel(self.client, TRIG_DUP_FUNC, data_type=sy.DataType.UINT8)
        create_virtual_channel(self.client, TRIG_DUP_FLOW, data_type=sy.DataType.UINT8)
        create_virtual_channel(self.client, TRIG_SEQ, data_type=sy.DataType.UINT8)
        create_virtual_channel(self.client, DUP_FUNC_KEY, data_type=sy.DataType.STRING)
        create_virtual_channel(self.client, SEQ_DONE, data_type=sy.DataType.UINT8)
        for ch in KEY_CHANNELS:
            create_virtual_channel(self.client, ch, data_type=sy.DataType.STRING)
        for c in CASES:
            self.client.statuses.set(
                sy.Status(
                    key=c.key,
                    name=c.name,
                    variant="disabled",
                    message="initialized",
                )
            )
        for key in ("44440001", "44440002"):
            self.client.statuses.set(
                sy.Status(
                    key=key,
                    name="duplicate_status_name",
                    variant="disabled",
                    message="initialized",
                )
            )
        for name, key in SEQ_ROWS:
            self.client.statuses.set(
                sy.Status(
                    key=key,
                    name=name,
                    variant="disabled",
                    message="initialized",
                )
            )
        super().setup()

    def teardown(self) -> None:
        names = [c.name for c in CASES] + [name for name, _ in SEQ_ROWS]
        for name in names:
            keys = [s.key for s in self._rows(name)]
            if keys:
                self.client.statuses.delete(keys)
        super().teardown()

    def _rows(self, name: str) -> list[sy.Status]:
        return [
            s for s in self.client.statuses.retrieve(search_term=name) if s.name == name
        ]

    def _wait_for_row(
        self, name: str, key: str, variant: sy.status.Variant, message: str
    ) -> None:
        def reached() -> bool | None:
            row = {s.key: s for s in self._rows(name)}.get(key)
            if row is not None and (row.variant, row.message) == (variant, message):
                return True
            return None

        if sy.poll(reached, timeout=5 * sy.TimeSpan.SECOND, interval=0.05) is None:
            self.fail(f"{name}: row {key} never became ({variant!r}, {message!r})")

    def _fire(
        self,
        trigger: str,
        rows: list[tuple[str, str, sy.status.Variant, str]],
        keys: list[tuple[str, str]],
    ) -> None:
        """Fire trigger. On a Driver, status.set returns the key of the last set that
        reached the Core once the Driver saved it, so wait for the rows and fire until
        each key channel shows its key."""
        self.writer.write(trigger, 1)
        if runtime(self.rack) == "Go":
            return
        for name, key, variant, message in rows:
            self._wait_for_row(name, key, variant, message)

        def keyed() -> bool | None:
            if all(self.read_tlm(channel, "") == key for channel, key in keys):
                return True
            self.writer.write(trigger, 1)
            return None

        if sy.poll(keyed, timeout=5 * sy.TimeSpan.SECOND, interval=0.25) is None:
            self.fail(f"{trigger}: the key channels never showed their keys")

    def verify_sequence_execution(self) -> None:
        self._verify_set()
        self._verify_warn_on_duplicate()
        self._verify_sequence_steps()

    def _verify_set(self) -> None:
        self.log("Firing set trigger: every case upserts its predefined row")
        self._fire(
            TRIG_SET,
            [(c.name, c.key, c.variant, c.message) for c in CASES],
            [(c.key_channel, c.key) for c in CASES],
        )
        for c in CASES:
            self.wait_for_eq(c.key_channel, c.key)
            rows = self._rows(c.name)
            if len(rows) != 1:
                self.fail(f"{c.name}: expected 1 row after set, got {len(rows)}")
            row = rows[0]
            if (row.variant, row.message) != (c.variant, c.message):
                self.fail(
                    f"{c.name}: expected upsert to ({c.variant!r}, {c.message!r}), "
                    f"got ({row.variant!r}, {row.message!r})"
                )

    def _verify_warn_on_duplicate(self) -> None:
        self.log("Firing set duplicate: warn and set only the first status")
        self._fire(
            TRIG_DUP_FUNC,
            [(DUP_NAME, DUP_KEYS[0], DUP_VARIANT, DUP_MESSAGE)],
            [(DUP_FUNC_KEY, DUP_KEYS[0])],
        )
        self.wait_for_eq(DUP_FUNC_KEY, DUP_KEYS[0])
        if not self.wait_for_notification("Found duplicate status names"):
            self.fail("duplicate set did not surface a multi-match warning")
        if not self.wait_for_notification(f'Several statuses are named "{DUP_NAME}"'):
            self.fail("the multi-match warning did not name the duplicate status")
        rows = {s.key: s for s in self._rows(DUP_NAME)}
        first = rows[DUP_KEYS[0]]
        if (first.variant, first.message) != (DUP_VARIANT, DUP_MESSAGE):
            self.fail(
                f"first match {DUP_KEYS[0]}: expected ({DUP_VARIANT!r}, "
                f"{DUP_MESSAGE!r}), "
                f"got ({first.variant!r}, {first.message!r})"
            )
        second = rows[DUP_KEYS[1]]
        if (second.variant, second.message) != ("disabled", "initialized"):
            self.fail(
                f"second match {DUP_KEYS[1]} should be unchanged, "
                f"got ({second.variant!r}, {second.message!r})"
            )

    def _verify_sequence_steps(self) -> None:
        self.log("Firing sequence trigger: every status.set step must set its row")
        self.writer.write(TRIG_SEQ, 1)
        self.wait_for_eq(SEQ_DONE, 1)
        # On a Driver, the sets can still be queued when the sequence ends.
        for name, key in SEQ_ROWS:
            variant, message = SEQ_EXPECTED[name]
            self._wait_for_row(name, key, variant, message)
            rows = self._rows(name)
            if len(rows) != 1:
                self.fail(f"{name}: expected 1 row after sequence, got {len(rows)}")
