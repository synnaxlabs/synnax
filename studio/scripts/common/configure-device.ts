// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Locator } from "playwright";

import { capture, fixtures } from "@/index";

import { DRIVER, expandTreeParent, fieldItem } from "./task";

/**
 * enterIdentifier clicks the identifier that the dialog suggests when it is
 * `identifier`, and types it in the Identifier field otherwise.
 */
export const enterIdentifier = async (
  session: capture.CaptureSession,
  modal: Locator,
  identifier: string,
): Promise<void> => {
  const suggestion = modal.getByRole("button", { name: identifier, exact: true });
  if (await suggestion.isVisible()) {
    await session.click(suggestion);
    return;
  }
  await session.click(fieldItem(modal, "Identifier").locator("input").first(), {
    text: true,
  });
  await session.type(identifier);
};

/**
 * configureDeviceScript returns a script that right-clicks `device`, an unconfigured
 * device, in the devices toolbar, selects Configure, enters the name and identifier of
 * `configured`, and saves. The device is simulated, and configuring it needs no Driver.
 * Throws when `configured` has no identifier.
 */
export const configureDeviceScript =
  (device: fixtures.SimulatedDevice, configured: fixtures.SimulatedDevice) =>
  async (session: capture.CaptureSession): Promise<void> => {
    const { name } = configured;
    const { identifier } = configured.properties;
    if (typeof identifier !== "string") throw new Error(`${name} has no identifier`);
    const driver = await fixtures.simulatedDriver({ devices: [device] });
    try {
      const { page } = session;
      await capture.logIn(session);
      await capture.clearPanel(session);
      await capture.openToolbar(session, "device");
      await capture.resizeToolbar(session, 400);
      const rack = capture.treeItem(page, "rack:", DRIVER);
      await session.waitFor(rack);
      await session.moveTo({ x: 800, y: 450 });

      session.startRecording();
      await session.hold(1500);

      await session.click(rack, { text: true });
      await expandTreeParent(session, device.treeParent);
      const item = capture.treeItem(page, device.treePrefix ?? "device:", device.name);
      await session.waitFor(item);
      await session.hold(600);
      await capture.contextMenu(session, item, "Configure");

      // EtherCAT slaves have their own dialog.
      const modal = page
        .locator(".console-configure, .console-ethercat-configure__frame")
        .first();
      const nameInput = modal.locator("input").first();
      await session.waitFor(nameInput);
      await session.zoom(modal);
      await session.hold(600);
      // Only the generic dialog focuses the name on open.
      await session.click(nameInput, { text: true });
      await session.press("ControlOrMeta+a");
      await session.type(name);
      await session.hold(500);
      await enterIdentifier(session, modal, identifier);
      await session.hold(600);
      await capture.clickButton(session, "Save");
      session.endZoom();
      await session.waitForHidden(modal);
      await session.waitFor(
        capture.treeItem(page, device.treePrefix ?? "device:", name),
      );
      await session.hold(3000);
    } finally {
      await driver.stop();
    }
  };
