// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { UDP } from "@/feature/udp";

const client = createTestClient();

describe("UDP.Socket commands", () => {
  it("should open the typed socket form from the connect command", async () => {
    const t = (): string =>
      `${Math.round(performance.now())}/${String(document.timeline.currentTime)}`;
    const modalHeight = (): string => {
      const m = document.querySelector<HTMLElement>(".console-device-connect-frame");
      return m == null ? "none" : `${m.offsetHeight}`;
    };
    const describe_ = (n: Node): string =>
      n instanceof Element
        ? `${n.tagName}.${String(n.className).slice(0, 80)} "${(n.textContent ?? "").slice(0, 60)}"`
        : `#text "${(n.textContent ?? "").slice(0, 60)}"`;
    const mo = new MutationObserver((records) => {
      for (const r of records) {
        if (
          !(r.target instanceof Element) ||
          r.target.closest(".console-device-connect-frame") == null
        )
          continue;
        for (const n of r.addedNodes)
          console.log(`[PROBE] ${t()} h=${modalHeight()} add ${describe_(n)}`);
        for (const n of r.removedNodes)
          console.log(`[PROBE] ${t()} h=${modalHeight()} remove ${describe_(n)}`);
        if (r.type === "characterData")
          console.log(`[PROBE] ${t()} h=${modalHeight()} text ${describe_(r.target)}`);
      }
    });
    mo.observe(document.body, { childList: true, subtree: true, characterData: true });
    const frames = (): void => {
      console.log(`[PROBE] ${t()} frame h=${modalHeight()}`);
      if (!stop) requestAnimationFrame(frames);
    };
    let stop = false;
    requestAnimationFrame(frames);
    onTestFinished(() => {
      stop = true;
      mo.disconnect();
    });
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: UDP.Socket.COMMANDS,
      client,
    });
    await openCommandPalette("Connect UDP");
    await selectCommand("Connect UDP device");
    expect(await screen.findByPlaceholderText("All interfaces")).toBeTruthy();
  });
});
