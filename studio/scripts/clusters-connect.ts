// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture, fixtures } from "@/index";

export const devServer = true;

const PROJECT = capture.PROJECT;
const CORE_NAME = "Local Core";

/** Mirrors DEV_DETACH_KEY in console/src/platform/core/detectConnection.ts. */
const DETACH_KEY = "synnax-dev-connection-detach";

/**
 * createProject gives the Core a project to open, so the shot ends in the
 * Console instead of on the project picker.
 */
const createProject = async (port: number): Promise<void> => {
  const client = fixtures.connect({ port });
  try {
    await client.projects.create({ name: PROJECT });
  } finally {
    await client.close();
  }
};

const coreItem = (session: capture.CaptureSession, name: string) =>
  session.page.locator(".console-core-list-item").filter({ hasText: name }).first();

/**
 * removeCore drops a Core from the list off camera. The session ships with a
 * "Local" entry, which does not answer on the capture's port.
 */
const removeCore = async (
  session: capture.CaptureSession,
  name: string,
): Promise<void> => {
  const item = coreItem(session, name);
  await item.click({ button: "right", timeout: 5000 });
  const menu = session.page.locator(".lyra-menu-context").first();
  await session.waitFor(menu);
  await menu
    .getByText(/^Remove/)
    .first()
    .click({ timeout: 5000 });
  await session.page
    .getByRole("button", { name: "Remove", exact: true })
    .click({ timeout: 5000 });
  await session.waitForHidden(item);
};

/**
 * Docs `console/clusters/connect`: add a Core from the Cores list, fill its name, host,
 * port, and security, connect, then log in and land in the Console with the connection
 * indicator reporting the Core reachable.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const { page } = session;
  const port = fixtures.defaultPort();
  await createProject(port);

  // The browser build connects to the Core that serves it, so it boots straight
  // to credentials. Detaching gives it the Cores list the desktop build shows.
  await page.evaluate(`localStorage.setItem(${JSON.stringify(DETACH_KEY)}, "1")`);
  await page.reload();

  const addCore = page
    .locator(".lyra-create-list-item")
    .filter({ hasText: "Add a Core" })
    .first();
  await session.waitFor(addCore);
  await removeCore(session, "Local");
  await session.settle(1500);
  await session.moveTo({ x: 756, y: 760 });

  session.startRecording();
  await session.hold(500);

  // No zoom: the dialog opens over the button.
  await session.click(addCore, { zoom: false });
  const modal = page.locator(capture.MODAL).first();
  await session.waitFor(modal);
  await session.hold(600);
  await session.zoom(modal);

  await session.click(modal.getByPlaceholder("Core name").first());
  await session.type(CORE_NAME);
  await session.hold(300);
  await session.click(modal.getByLabel(/^Host/).first());
  await session.type("localhost");
  // The port field defaults to 9090, the port this shot's Core runs on.
  await session.hold(800);
  // This shot's Core serves no TLS.
  await session.click(modal.getByText("TLS", { exact: true }).first());
  await session.click(page.getByRole("option", { name: "None", exact: true }).first());
  await session.hold(500);

  await capture.clickButton(session, "Connect");
  await session.waitForHidden(modal);
  session.endZoom();

  const item = coreItem(session, CORE_NAME);
  await session.waitFor(item);
  await session.hold(2000);
  await session.click(item.locator(".console-core-list-item__name").first(), {
    zoom: false,
    text: true,
  });

  const username = page.locator(".lyra-field__username input").first();
  await session.waitFor(username);
  await session.hold(700);
  await session.click(username);
  await session.type("synnax");
  await session.hold(300);
  await session.click(page.locator(".lyra-field__password input").first());
  await session.type("synnax-test-password");
  await session.hold(500);
  await session.click(page.getByRole("button", { name: "Log in" }).first(), {
    zoom: false,
  });

  const project = page
    .locator(".console-project-splash__items [data-menu-key]")
    .filter({ hasText: PROJECT })
    .first();
  await session.waitFor(project);
  await session.hold(1200);
  await session.click(project, { zoom: false, text: true });

  await session.waitFor(page.locator(".console-palette button").first());
  await session.hold(1600);
  // Under the indicator, not on it: the cursor sprite draws down and right of
  // its point, so aiming at the badge would cover it.
  await session.moveTo({ x: 1420, y: 110 });
  await session.hold(500);
};
