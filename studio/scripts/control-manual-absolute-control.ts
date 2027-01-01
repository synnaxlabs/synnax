// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture, fixtures } from "@/index";

import { createValveSchematic } from "./common/valve-schematic";

const ABSOLUTE = "You have absolute control. Click to return control.";

/**
 * Docs `control/manual/absolute-control`: right-click a valve and select Take absolute
 * control. The control icon beside the valve turns solid, and its tooltip says what
 * that means.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const valve = await fixtures.echoValve();
  try {
    const { page } = session;
    const symbol = await createValveSchematic(session, valve);
    const icon = symbol.locator(".pluto-control-icon").first();

    session.startRecording();
    await session.hold(1800);

    await capture.contextMenu(session, symbol, "Take absolute control");
    await session.waitFor(
      symbol.locator(".pluto-control-icon.pluto-holder-button--absolute"),
    );
    await session.waitFor(page.locator(".pluto-control-legend__entry").first());
    const body = await symbol.boundingBox();
    if (body == null) throw new Error("valve is hidden");
    // Off the icon so its fill reads, then on it for the tooltip.
    await session.moveTo({ x: body.x + body.width + 90, y: body.y + body.height / 2 });
    await session.hold(1000);
    await session.moveTo(icon);
    await session.waitFor(page.getByText(ABSOLUTE, { exact: true }).first());
    await session.hold(3000);
  } finally {
    await valve.stop();
  }
};
