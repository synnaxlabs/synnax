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

import { openProject } from "./desktop";
import { CORE_RACK, type Server } from "./server";
import { fieldItem } from "./task";

const SIFT_PORT = 50551;
const SIFT_HOST = "localhost";

/** The name of the Sift environment that `siftScript` creates. */
export const CONNECTION = "Sift";

/** The Sift asset the videos send data to. */
export const ASSET = "TPC";

/** The API key the connect video types. The fake accepts every key. */
const API_KEY = "sk-7f3a9c41e2b84d6f";

/** The fake Sift server and how to connect it from the Console. */
export const SIFT: Server = {
  server: { protocol: "sift", port: SIFT_PORT },
  rack: CORE_RACK,
  command: "Connect Sift",
  title: "Sift",
  name: CONNECTION,
  treePrefix: "sift_environment:",
  fill: async (session, modal) => {
    const { page } = session;
    await session.click(modal.getByLabel(/^Host/).first());
    await session.type(SIFT_HOST);
    await session.hold(300);
    await session.click(fieldItem(modal, "Port").locator("input").first());
    await session.press("ControlOrMeta+a");
    await session.type(`${SIFT_PORT}`);
    await session.hold(300);
    await session.click(modal.getByText("Select a secret", { exact: true }).first(), {
      text: true,
    });
    const newSecret = page
      .locator(".lyra-select__dialog:visible")
      .getByText("Create secret", { exact: true })
      .first();
    await session.waitFor(newSecret);
    await session.hold(400);
    await session.click(newSecret, { text: true });
    const secret = page.locator(capture.MODAL).last();
    const value = secret.getByPlaceholder("Value", { exact: true }).first();
    await session.waitFor(value);
    await session.hold(600);
    await session.click(value);
    await session.type(API_KEY);
    await session.hold(500);
    await session.click(secret.getByRole("button", { name: "Create", exact: true }));
    await session.waitFor(modal.getByText(`${CONNECTION} API key`, { exact: true }));
    await session.click(
      fieldItem(modal, "Encryption").getByText("None", { exact: true }),
      { text: true },
    );
  },
};

/** createEnvironment creates a Sift environment for the fake on the Core rack. */
const createEnvironment = async (): Promise<void> => {
  const client = fixtures.connect();
  try {
    const [rack] = await client.racks.retrieve({ integrations: "sift" });
    const key = await client.secrets.create({
      source: "stored",
      name: "Sift API key",
      value: "studio",
    });
    await client.sift.environments.create({
      rack: rack.key,
      name: CONNECTION,
      address: { host: SIFT_HOST, port: SIFT_PORT },
      transport: { type: "plaintext" },
      apiKey: key.key,
    });
  } finally {
    await client.close();
  }
};

/**
 * siftScript returns a script that runs the fake Sift server and the TPC world, creates
 * a Sift environment for the fake, opens the TPC project, and records `shot`. It stops
 * each fixture that started, also when a later one fails. The script module must export
 * `desktop = true`, so the video shows only the features of a release.
 */
export const siftScript =
  (shot: (session: capture.CaptureSession, world: fixtures.World) => Promise<void>) =>
  async (session: capture.CaptureSession): Promise<void> => {
    const sift = await fixtures.simulator({ protocol: "sift", port: SIFT_PORT });
    try {
      const world = await fixtures.testStand({ now: () => session.now() });
      try {
        await createEnvironment();
        await openProject(session, world.project);
        await shot(session, world);
      } finally {
        await world.stop();
      }
    } finally {
      await sift.stop();
    }
  };

/**
 * chooseChannels searches the channel list inside `within` and checks each channel.
 * `search` is text that lists every one of them.
 */
export const chooseChannels = async (
  session: capture.CaptureSession,
  within: Locator,
  search: string,
  channels: string[],
): Promise<void> => {
  await session.click(within.getByPlaceholder("Search channels...").first());
  await session.type(search);
  await session.hold(500);
  for (const name of channels) {
    const check = within.getByRole("checkbox", { name: `Select ${name}`, exact: true });
    await session.waitFor(check);
    // A line below the visible part of the list is in the page, under the footer.
    await check.scrollIntoViewIfNeeded();
    await session.settle(200);
    await session.click(check);
    await session.hold(250);
  }
};

/**
 * fillUpload picks the asset and the channels in the open Upload to Sift dialog, then
 * clicks Upload and waits until the dialog closes. `search` is text that lists every
 * one of the channels.
 */
export const fillUpload = async (
  session: capture.CaptureSession,
  modal: Locator,
  search: string,
  channels: string[],
): Promise<void> => {
  const { page } = session;
  // The modal zooms in as it opens, and the camera frames its box at the start.
  await session.settle(300);
  await session.zoom(modal);
  const asset = modal.getByText("Select asset", { exact: true }).first();
  await session.waitFor(asset);
  await session.click(asset, { text: true });
  await session.settleWall(1200);
  const tpc = page.getByRole("option", { name: ASSET, exact: true }).first();
  await session.waitFor(tpc);
  await session.click(tpc, { text: true });
  await chooseChannels(session, modal, search, channels);
  // The camera followed the clicks in the channel list, so frame the modal again.
  await session.zoom(modal);
  await session.hold(900);
  await session.click(modal.getByRole("button", { name: "Upload", exact: true }));
  session.endZoom();
  await session.waitForHidden(modal);
};
