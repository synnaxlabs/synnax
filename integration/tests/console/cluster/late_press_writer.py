#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import threading
import time
from dataclasses import dataclass

import synnax as sy
from console.case import ConsoleCase
from console.schematic import Schematic, Valve
from framework.utils import hold
from tests.console.schematic.select_readout import create_state_channel

# Keeps the text of each toast that ever shows, with the time it showed.
OBSERVE = """() => {
  window.probe = [];
  const seen = new WeakSet();
  const scan = () => document.querySelectorAll('.lyra-notification').forEach((e) => {
    if (seen.has(e)) return;
    seen.add(e);
    window.probe.push([Date.now() / 1000, e.innerText.replaceAll('\\n', ' | ')]);
  });
  new MutationObserver(scan).observe(document.body, {childList: true, subtree: true});
}"""
SHORT = 5.0
LONG = 22.0


@dataclass
class Arrival:
    value: float
    seen: float
    stamp: float


class LatePressWriter(ConsoleCase):
    """Measure how late a valve press reaches the Core after a silent link. A probe for
    SY-8165: it reports numbers and asserts nothing about them.
    """

    proxied = True

    def setup(self) -> None:
        self.set_manual_timeout(900)
        super().setup()

    def run(self) -> None:
        state, command = (create_state_channel(self.client) for _ in range(2))
        self.arrivals: list[Arrival] = []
        self.ready = threading.Event()
        self.done = threading.Event()
        self.failure: BaseException | None = None
        echo = threading.Thread(target=self.echo, args=(state, command), daemon=True)
        echo.start()
        try:
            assert self.ready.wait(15), f"The echo did not start: {self.failure!r}"
            schematic = self.console.pages.create(Schematic, f"late_press_{state}")
            self._cleanup_pages.append(schematic.page_name)
            valve = schematic.create_symbol(
                Valve(label="probe", state_channel=state, command_channel=command)
            )
            schematic.disable_edit()
            hold(1, reason="the first state reaches the Console")
            self.x, self.y = valve.center
            self.page.evaluate(OBSERVE)
            for i in range(1, 4):
                self.press_and_report(f"warm {i}: link up before", stall=0)
                self.press_and_report(f"silent 22 s, live writer, try {i}", stall=LONG)
                self.press_and_report(f"silent 22 s, no writer, try {i}", stall=LONG)
            for i in range(1, 3):
                self.press_and_report(f"warm {i}: link up before", stall=0)
                self.press_and_report(
                    f"silent 22 s, press at 18 s, try {i}", stall=LONG, at=18
                )
            self.press_and_report("warm: link up before", stall=0)
            self.press_and_report("silent 5 s, two presses", stall=SHORT, presses=2)
        finally:
            self.done.set()
            echo.join(10)
        assert self.failure is None, f"The echo failed: {self.failure!r}"

    def echo(self, state: str, command: str) -> None:
        """Act as a device: follow the newest command, and write the state at 10 Hz,
        past the proxy."""
        try:
            value = 0.0
            with (
                self.client.open_streamer(command) as streamer,
                self.client.open_writer(sy.Timestamp.now(), state) as writer,
            ):
                self.ready.set()
                while not self.done.is_set():
                    frame = streamer.read(timeout=0.1)
                    seen = time.time()
                    if frame is not None:
                        for v in frame[command]:
                            value = float(v)
                            self.arrivals.append(Arrival(value, seen, 0))
                    writer.write({"time": sy.Timestamp.now(), state: value})
        except BaseException as e:
            self.failure = e
            self.ready.set()

    def click(self) -> float:
        at = time.time()
        self.page.mouse.click(self.x, self.y)
        return at

    def press_and_report(
        self,
        name: str,
        *,
        stall: float,
        at: float = 0.2,
        presses: int = 1,
        gap: float = 0.25,
    ) -> None:
        link = self.proxies[0]
        self.arrivals.clear()
        start = time.time()
        if stall > 0:
            link.stall()
            hold(at, reason="the press falls in the silence")
        times = [self.click()]
        for _ in range(presses - 1):
            hold(max(0, times[-1] + gap - time.time()), reason="the gap of a person")
            times.append(self.click())
        prompt = self.page.get_by_label("Commands", exact=True).count() > 0
        if stall > 0:
            hold(max(0, start + stall - 0.3 - time.time()), reason="the silence")
            hold(max(0, start + stall - time.time()), reason="the silence")
            link.resume()
        hold(6 if stall > 0 else 2, reason="a late command arrives")
        self.log(
            "PROBE "
            + json.dumps(
                {
                    "case": name,
                    "arrivals": [
                        [a.value, round(a.seen - times[0], 2)] for a in self.arrivals
                    ],
                    "prompt": prompt,
                    "toasts": [
                        [round(at - times[0], 1), text]
                        for at, text in self.page.evaluate("window.probe.splice(0)")
                    ],
                }
            )
        )
        if prompt:
            self.page.keyboard.press("Escape")
        hold(3, reason="the Console settles")
