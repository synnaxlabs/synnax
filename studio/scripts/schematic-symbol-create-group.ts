// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture } from "@/index";

/**
 * Docs `console/schematics/symbol-create-group`: in the symbols browser, click New
 * group at the end of the group list, name the group, and create it; the new group
 * joins the library and opens empty.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const { page } = session;
  await capture.logIn(session);

  await capture.createComponent(session, "Schematic");
  await session.waitFor(page.locator(".pluto-diagram").first());
  await capture.selectToolbarTab(session, "Symbols");
  await session.moveTo({ x: 800, y: 450 });

  session.startRecording();
  await session.hold(1800);

  await session.click(
    page.getByRole("button", { name: "New group", exact: true }).first(),
    { zoom: false },
  );
  const name = page.locator(capture.MODAL).getByPlaceholder("Name").first();
  await session.waitFor(name);
  await session.hold(600);
  await session.zoom(page.locator(capture.MODAL).first());

  await session.click(name);
  await session.type("Test stand");
  await session.hold(600);
  await capture.clickButton(session, "Create");
  session.endZoom();
  await session.waitForHidden(name);

  const group = page
    .locator(".console-schematic__symbols-groups-item")
    .filter({ hasText: "Test stand" })
    .first();
  await session.waitFor(group);
  // Custom groups come last in the group list, which scrolls.
  await group.scrollIntoViewIfNeeded();
  await session.hold(800);
  await session.click(group, { text: true, zoom: false });
  await session.hold(600);
  // Clear the cursor off the new group so its name stays readable.
  await session.moveTo({ x: 800, y: 450 });
  await session.hold(2800);
};
