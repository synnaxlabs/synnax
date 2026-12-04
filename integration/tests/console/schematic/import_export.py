#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import re
import tempfile
from collections import Counter

from playwright.sync_api import expect
from pydantic import JsonValue

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic
from console.schematic.symbol import edit_toggle
from framework.utils import (
    assert_envelope,
    get_core_fixture_path,
    named_envelope_copy,
)
from x import random_name

RELEASED = "schematic/testdata/released/v0.62.0"
TEE = "cross_junction"
# The symbol handles of shared_points.json that its lines hold.
HANDLES = {
    ("vent_a", "1"),
    ("vent_a", "2"),
    ("vent_b", "2"),
    ("vent_c", "1"),
    ("drain_a", "1"),
    ("drain_a", "2"),
    ("drain_b", "1"),
}


def _node(stored: sy.Schematic, key: str) -> sy.schematic.Node:
    node = next((n for n in stored.nodes if n.key == key), None)
    if node is None:
        raise AssertionError(f"No node {key}")
    return node


def _tees(stored: sy.Schematic) -> list[str]:
    return [
        n.key
        for n in stored.nodes
        if getattr(getattr(n.config, "spec", None), "name", None) == TEE
    ]


def _held(stored: sy.Schematic) -> Counter[tuple[str, str]]:
    """How many lines hold each handle, by node key and handle."""
    return Counter(
        (h.node, h.param) for e in stored.edges for h in (e.source, e.target)
    )


def _converted(stored: sy.Schematic) -> bool:
    held = _held(stored)
    return (
        len(_tees(stored)) == 2
        and max(held.values()) == 1
        and all(held[h] == 1 for h in HANDLES)
    )


def _rekey_lines(path: str, directory: str) -> str:
    """Copy the envelope at path into directory, with a new key for each line whose
    key is also a symbol key. The Console cannot open a schematic whose line and
    symbol share a key, since it reads their configs from one map by key.

    :returns: The path of the copy.
    """
    with open(path, encoding="utf-8") as f:
        envelope = json.load(f)
    symbols = {n["key"] for n in envelope["nodes"]}
    for edge in envelope["edges"]:
        if edge["key"] in symbols:
            edge["key"] = f"line_{edge['key']}"
    copy = os.path.join(directory, os.path.basename(path))
    with open(copy, "w", encoding="utf-8") as f:
        json.dump(envelope, f)
    return copy


def _exported(exported: dict[str, JsonValue], key: str) -> dict[str, JsonValue]:
    nodes = exported.get("nodes")
    assert isinstance(nodes, list), f"Expected nodes in the export, got {nodes}"
    for node in nodes:
        if isinstance(node, dict) and node.get("key") == key:
            return node
    raise AssertionError(f"No node {key} in the export")


class ImportExport(ConsoleCase):
    """Import two schematics that the v0.62 release exported. Check that a locked
    group keeps its lock, and that edit mode puts a tee at each connection point that
    lines share. Then name a group, flip a symbol, and export.
    """

    def run(self) -> None:
        suffix = random_name()
        self.test_locked_groups(f"locked_groups_{suffix}")
        self.test_shared_points(f"shared_points_{suffix}")

    def _import(self, fixture: str, name: str, *, rekey: bool = False) -> Schematic:
        path = get_core_fixture_path(f"{RELEASED}/{fixture}")
        with tempfile.TemporaryDirectory() as directory:
            if rekey:
                path = _rekey_lines(path, directory)
            with named_envelope_copy(path, name=name) as tmp:
                self.console.pages.import_file(tmp, name=name)
        self._cleanup_pages.append(name)
        return Schematic.from_open_page(
            layout=self.console.layout, client=self.client, name=name
        )

    def test_locked_groups(self, name: str) -> None:
        """Test that the lock of a v0.62 group moves onto its node, then export a named
        group, a flipped symbol, and the order.
        """
        self.log("Testing the import of locked groups")
        schematic = self._import("locked_groups.json", name)
        schematic.wait_for_stored(
            lambda s: (
                _node(s, "locked").locked
                and not _node(s, "open").locked
                and _node(s, "valve").parent == "locked"
                and _node(s, "pump").parent == "open"
            ),
            what="the lock on the group node",
        )
        schematic.enable_edit()
        layers = schematic.layers
        layers.show()
        unlock = layers.item("locked").get_by_role("button", name=re.compile("^Unlock"))
        expect(unlock).to_have_count(1)

        group_name = f"group_{random_name()}"
        self.console.layout.rename_in_place(layers.item("open"), group_name)
        schematic.wait_for_stored(
            lambda s: getattr(_node(s, "open").config, "name", None) == group_name,
            what="the group name",
        )
        box = schematic.node("pump").bounding_box()
        assert box is not None
        schematic.page.mouse.dblclick(
            box["x"] + box["width"] / 2, box["y"] + box["height"] / 2
        )
        schematic.wait_for_selection({"pump"})
        schematic.press("Shift+H")
        schematic.wait_for_stored(
            lambda s: bool(getattr(_node(s, "pump").config, "mirrored", False)),
            what="the flipped pump",
        )

        exported = self.console.pages.export(name)
        assert_envelope(exported, envelope_type="schematic", min_version=1, name=name)
        locked, opened = _exported(exported, "locked"), _exported(exported, "open")
        assert locked.get("locked") is True, f"Expected the lock in {locked}"
        assert opened.get("locked") in (None, False), f"Expected no lock in {opened}"
        config = opened.get("config")
        assert isinstance(config, dict) and config.get("name") == group_name, (
            f"Expected the group name in {opened}"
        )
        pump = _exported(exported, "pump").get("config")
        assert isinstance(pump, dict) and pump.get("mirrored") is True, (
            f"Expected the flip in {pump}"
        )
        assert _exported(exported, "tank").get("z_index") == 2
        assert locked.get("z_index") == -1
        schematic.close()

    def test_shared_points(self, name: str) -> None:
        """Test that edit mode puts a tee at each connection point that lines share,
        and that an undo does not take the tees back.
        """
        self.log("Testing the tees at shared connection points")
        schematic = self._import("shared_points.json", name, rekey=True)
        enable = edit_toggle(schematic.page, "Enable editing")
        disable = edit_toggle(schematic.page, "Disable editing")
        expect(enable.or_(disable)).to_be_visible()
        if enable.count() > 0:
            held = _held(schematic.stored())
            assert held[("tank", "1")] == 3 and held[("tank", "4")] == 2, (
                f"Expected the shared points in view mode, got {dict(held)}"
            )
            assert not _tees(schematic.stored()), "Expected no tees in view mode"
            schematic.enable_edit()
        stored = schematic.wait_for_stored(
            _converted, what="a tee at each shared point"
        )
        tees = sorted(_tees(stored))

        start = _node(stored, "vent_c").position
        schematic.node("vent_c").click()
        schematic.wait_for_selection({"vent_c"})
        schematic.node("vent_c").focus()
        schematic.page.keyboard.press("ArrowRight")
        schematic.wait_for_stored(
            lambda s: _node(s, "vent_c").position != start, what="the nudge"
        )
        schematic.press("ControlOrMeta+Z")
        schematic.wait_for_stored(
            lambda s: _node(s, "vent_c").position == start, what="the nudge undone"
        )
        schematic.press("ControlOrMeta+Z")
        changed = sy.poll(
            lambda: True if sorted(_tees(schematic.stored())) != tees else None,
            timeout=2,
            interval=0.2,
        )
        assert changed is None, f"Expected the undo to keep the tees {tees}"
        assert _converted(schematic.stored())
        schematic.close()
