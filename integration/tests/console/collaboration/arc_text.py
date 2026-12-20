#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.arc import ArcClient
from console.case import ConsoleCase
from x import random_name


class ArcText(ConsoleCase):
    """Type in one Arc program from two Consoles at the same time. The keys of the two
    alternate with no wait between them, so each editor takes edits while it makes its
    own.

    The program is all comments, since Monaco completes words only outside of them.
    """

    proxied = True
    arc: sy.Arc

    def setup(self) -> None:
        super().setup()
        self.arc = self.client.arcs.create(
            name=f"shared_arc_{random_name()}",
            text=sy.Text(raw="// top\n// bottom"),
            mode="text",
        )

    def teardown(self) -> None:
        for proxy in self.proxies:
            proxy.resume()
        self.client.arcs.delete(self.arc.key)
        super().teardown()

    def run(self) -> None:
        first = self.console.arc
        first.open(self.arc.name)
        second_console = self.open_console()
        second_console.layout.select_tab(self.arc.name)
        second = second_console.arc
        for arc in (first, second):
            arc.wait_for_text(lambda t: t == "// top\n// bottom", what="the program")

        self.log("Testing different lines")
        first.place_cursor(line=1, column=6)
        second.place_cursor(line=2, column=9)
        self.type_together(first, " ABCDEFGH", second, " 12345678")
        self.wait_for_both(first, second, "// top ABCDEFGH\n// bottom 12345678")

        self.log("Testing one line")
        # Each key of the second Console moves the text under the first one's cursor.
        first.place_cursor(line=1, column=15)
        second.place_cursor(line=1, column=3)
        self.type_together(first, "IJKLMNOP", second, "12345678")
        self.wait_for_both(
            first, second, "// 12345678top ABCDEFGHIJKLMNOP\n// bottom 12345678"
        )

        self.log("Testing a line break above the other cursor")
        first.place_cursor(line=2, column=18)
        second.place_cursor(line=1, column=31)
        self.type_together(first, "abcdefgh", second, "\n// new1")
        self.wait_for_both(
            first,
            second,
            "// 12345678top ABCDEFGHIJKLMNOP\n// new1\n// bottom 12345678abcdefgh",
        )

        self.log("Testing the same place while a link is silent")
        # Each Console types a whole word before it sees any of the other's.
        first.place_cursor(line=2, column=7)
        second.place_cursor(line=2, column=7)
        self.proxies[1].stall()
        self.type_together(first, "left", second, "SIDE")
        self.proxies[1].resume()
        ends = [
            "// 12345678top ABCDEFGHIJKLMNOP\n"
            f"// new1{words}\n"
            "// bottom 12345678abcdefgh"
            for words in ("leftSIDE", "SIDEleft")
        ]
        text = first.wait_for_text(
            lambda t: t in ends, what="both words whole, one after the other"
        )
        self.wait_for_both(first, second, text)

    def type_together(
        self, first: ArcClient, first_text: str, second: ArcClient, second_text: str
    ) -> None:
        """Type two texts of one length, a key in each Console in turn."""
        for a, b in zip(first_text, second_text, strict=True):
            first.layout.page.keyboard.type(a)
            second.layout.page.keyboard.type(b)

    def wait_for_both(self, first: ArcClient, second: ArcClient, text: str) -> None:
        """Wait until both editors show the text and the Core stores it."""
        for name, arc in (("first", first), ("second", second)):
            arc.wait_for_text(lambda t: t == text, what=f"{text!r} in the {name}")

        def stored() -> str:
            source = self.client.arcs.retrieve(key=self.arc.key).source
            assert source.mode == "text"
            return source.text.raw

        assert sy.poll(
            lambda: True if stored() == text else None, timeout=5, interval=0.1
        ), f"The Core should store {text!r}, but holds {stored()!r}"
