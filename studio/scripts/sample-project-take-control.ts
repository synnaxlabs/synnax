// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture } from "@/index";

import {
  automationIcon,
  button,
  controlIcon,
  openSample,
  ownIcon,
  symbol,
  toggle,
  watchTank,
} from "./common/sample";

export const desktop = true;
export const live = true;

/**
 * Docs `get-started/sample-project/take-control`: take the vent valve with its control
 * icon and open it, then click Start. The Press sequence cannot close the vent valve,
 * so the pressure levels off. Close the vent valve and return control with the icon,
 * and the test goes on.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const { page } = session;
  await openSample(session);
  const tank = await watchTank();
  try {
    const vent = symbol(page, "Vent valve");
    const ventBox = await vent.boundingBox();
    const readout = await symbol(page, "Tank pressure").boundingBox();
    if (ventBox == null || readout == null) throw new Error("the schematic is hidden");
    // Beside the pressure readout, where no symbol shows its channel tooltip over it.
    const rest = {
      x: ventBox.x + ventBox.width / 2,
      y: readout.y + readout.height / 2,
    };
    await capture.startShot(session, { at: capture.PARK, hold: 1800 });
    await session.zoom(
      [
        vent,
        symbol(page, "Tank pressure"),
        symbol(page, "Start"),
        symbol(page, "Abort"),
      ],
      1.5,
    );
    await session.hold(800);
    await session.click(controlIcon(vent));
    await session.waitFor(ownIcon(vent));
    await session.hold(600);
    await session.click(toggle(vent));
    await session.moveTo(rest);
    await session.waitFor(() => tank.vent === 1);
    await session.hold(800);
    await session.click(button(page, "Start"));
    await session.moveTo(rest);
    await session.waitFor(() => tank.press === 1);
    // With both valves open, the tank settles near 142 psi.
    await session.waitFor(() => tank.pressure > 125, 3600);
    await session.hold(1500);
    await session.click(toggle(vent));
    // The test runs on wall time, which outpaces the capture. A release after the
    // 10 s hold ends blocks the vent command, and the test stalls, so the cursor
    // waits beside the icon, clear of the valve's tooltip.
    const iconBox = await controlIcon(vent).boundingBox();
    if (iconBox == null) throw new Error("the vent valve has no control icon");
    await session.moveTo({
      x: ventBox.x - 24,
      y: iconBox.y + iconBox.height / 2,
    });
    await session.waitFor(() => tank.vent === 0);
    await session.click(controlIcon(vent));
    await session.waitFor(automationIcon(vent));
    session.endZoom();
    await session.moveTo(capture.PARK);
    // The test goes on: the sequence holds at 300 psi, then vents.
    await session.waitFor(() => tank.press === 0, 3600);
    await session.waitFor(() => tank.vent === 1, 3600);
    await session.hold(2500);
  } finally {
    await tank.stop();
  }
};
