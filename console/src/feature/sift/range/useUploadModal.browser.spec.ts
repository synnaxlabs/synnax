// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  type channel,
  DataType,
  type ranger,
  sift,
  type task,
  TimeRange,
  TimeStamp,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import type { CrudeTimeRange } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { chooseChannel, searchChooser } from "@/platform/channel/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { renderModalOpener } from "@/platform/modals/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { answerNextCommand, type CommandAnswer } from "@/platform/task/testutil";
import {
  CaptureStatuses,
  findDialogTriggerByText,
  pickOption,
  resizePage,
} from "@/testutil";

const client = createTestClient();

const createRange = async () =>
  await createTestRange(client, {
    name: uniqueName("hotfire"),
    timeRange: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2)),
  });

// Opens the dialog on one range or time span, and returns the statuses it raises.
const openModal = async (
  name: string,
  source: ranger.Key | CrudeTimeRange,
  c = client,
): Promise<() => Status.NotificationSpec[]> => {
  let statuses: Status.NotificationSpec[] = [];
  await renderModalOpener(Sift.Range.useUploadModal, [{ name, source }], {
    client: c,
    extra: createElement(CaptureStatuses, { onStatuses: (s) => (statuses = s) }),
  });
  return () => statuses;
};

const listAssets = (assets: string[]): CommandAnswer => ({
  data: { assets, last: assets.at(-1) ?? "" },
});

// Picks the device through the trigger that shows from, once scan answers its asset
// list. The device list pages, so a search finds the device however many the Core
// holds.
const pickDevice = async (
  scan: task.Task,
  name: string,
  answer: CommandAnswer,
  from = "Select environment",
) => {
  const { answered } = await answerNextCommand(client, scan, {
    type: Sift.Environment.LIST_ASSETS_COMMAND_TYPE,
    ...answer,
  });
  fireEvent.click(await findDialogTriggerByText(from));
  await pickOption(name, "Search environments...");
  await answered;
};

const clickUpload = () =>
  fireEvent.click(screen.getByRole("button", { name: /Upload/ }));

const createScanTask = async () => {
  const rack = await createRunningRack(client, "sift");
  const scan = await rack.createTask({
    name: uniqueName("sift_scan"),
    type: sift.SCAN_TYPE,
    config: {},
  });
  return { rack, scan };
};

// A queued upload names the status that reports its progress.
const QUEUED: CommandAnswer = {
  data: { status: "5c1e7a0b-2d3f-4e6a-8b9c-0d1e2f3a4b5c" },
};

// Picks the device, the asset Sift lists last, and the channel, then uploads. Returns
// once Upload is clicked, with a promise of the upload command that resolves once scan
// answers it.
const fillAndUpload = async (
  scan: task.Task,
  dev: sift.environment.Environment,
  ch: channel.Channel,
  answer: CommandAnswer = QUEUED,
) => {
  await pickDevice(scan, dev.name, listAssets(["pad", "stand"]));
  expect(await screen.findByText("stand")).toBeTruthy();
  await chooseChannel(ch.name);
  const { answered } = await answerNextCommand(client, scan, {
    type: sift.UPLOAD_COMMAND_TYPE,
    ...answer,
  });
  clickUpload();
  return { answered };
};

describe("Sift.Range.useUploadModal", () => {
  // The dialog picks the only Sift device on its own, so two keep the pick empty.
  beforeAll(async () => {
    await createSiftEnvironment(client);
    await createSiftEnvironment(client);
  });

  it("should stack the environment and the asset at the same size", async () => {
    await resizePage(1280, 800);
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    const environment = (await screen.findByText("Sift environment")).parentElement!;
    const asset = screen.getByText("Asset").parentElement!;
    const [above, below] = [environment, asset].map((el) => el.getBoundingClientRect());
    expect(above.height).toBe(below.height);
    expect(above.width).toBe(below.width);
    expect(above.bottom).toBeLessThan(below.top);
  });

  it("should pick the device when it is the only one the user can see", async () => {
    const dev = await createSiftEnvironment(client);
    const rng = await createRange();
    const restricted = await createTestClientWithPolicy(client, {
      name: uniqueName("policy"),
      objects: [
        sift.environment.resourceID(dev.key),
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    });
    await openModal(rng.name, rng.key, restricted);
    expect(await findDialogTriggerByText(dev.name)).toBeTruthy();
  });

  it("should require a device, an asset, and channels", async () => {
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    expect(await screen.findByText(`Upload ${rng.name} to Sift`)).toBeTruthy();
    clickUpload();
    expect(await screen.findByText("Device is required")).toBeTruthy();
    expect(screen.getByText("Asset is required")).toBeTruthy();
    expect(screen.getByText("Select at least one channel")).toBeTruthy();
  });

  it("should queue an upload on the scan task of the device's rack", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const data = await newStoredChannel(client);
    const rng = await createRange();
    const statuses = await openModal(rng.name, rng.key);
    const cmd = await (await fillAndUpload(scan, dev, data)).answered;
    expect(cmd.args).toEqual({
      environment: dev.key,
      range: rng.key,
      channels: [data.key],
      asset: "stand",
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(statuses().map((s) => s.message)).toContain("Queued upload to Sift"),
    );
  });

  it("should start again at the last asset of a new device", async () => {
    const { rack, scan } = await createScanTask();
    const first = await createSiftEnvironment(client, { rack: rack.key });
    const second = await createSiftEnvironment(client, { rack: rack.key });
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    await pickDevice(scan, first.name, listAssets(["stand"]));
    expect(await screen.findByText("stand")).toBeTruthy();
    await pickDevice(scan, second.name, listAssets(["pad"]), first.name);
    expect(await findDialogTriggerByText("pad")).toBeTruthy();
    expect(screen.queryByText("stand")).toBeNull();
  });

  it("should leave the asset empty when the assets of a new device fail to list", async () => {
    const { rack, scan } = await createScanTask();
    const first = await createSiftEnvironment(client, { rack: rack.key });
    const second = await createSiftEnvironment(client, { rack: rack.key });
    const rng = await createRange();
    const statuses = await openModal(rng.name, rng.key);
    await pickDevice(scan, first.name, listAssets(["stand"]));
    expect(await screen.findByText("stand")).toBeTruthy();
    await pickDevice(
      scan,
      second.name,
      { variant: "error", message: "Sift is unreachable" },
      first.name,
    );
    await waitFor(() =>
      expect(statuses().map((s) => s.message)).toContain("Failed to list Sift assets"),
    );
    expect(screen.queryByText("stand")).toBeNull();
  });

  it("should name a new asset only through New asset", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    await pickDevice(scan, dev.name, listAssets([]));
    fireEvent.click(screen.getByRole("button", { name: /New asset/ }));
    fireEvent.change(await screen.findByPlaceholderText("Asset name"), {
      target: { value: " Rig 2 " },
    });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    const trigger = await findDialogTriggerByText("Rig 2");
    expect(trigger.textContent).not.toContain(" Rig 2 ");
  });

  it("should queue an upload of a plain time span", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const data = await newStoredChannel(client);
    const tr = new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2));
    await openModal("Hotfire plot", tr.numeric);
    expect(await screen.findByText("Upload Hotfire plot to Sift")).toBeTruthy();
    const start = tr.start.toString("dateTime", "local");
    expect(screen.getByText(start, { exact: false })).toBeTruthy();
    const cmd = await (await fillAndUpload(scan, dev, data)).answered;
    expect(cmd.args).toEqual({
      environment: dev.key,
      timeRange: {
        start: tr.start.valueOf().toString(),
        end: tr.end.valueOf().toString(),
      },
      channels: [data.key],
      asset: "stand",
    });
  });

  it("should keep the asset when a new asset name is only spaces", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    await pickDevice(scan, dev.name, listAssets(["stand"]));
    await findDialogTriggerByText("stand");
    fireEvent.click(screen.getByRole("button", { name: /New asset/ }));
    fireEvent.change(await screen.findByPlaceholderText("Asset name"), {
      target: { value: "   " },
    });
    fireEvent.click(screen.getByRole("button", { name: /Save/ }));
    await waitFor(() => expect(screen.queryByPlaceholderText("Asset name")).toBeNull());
    expect(await findDialogTriggerByText("stand")).toBeTruthy();
  });

  it("should not list calculated channels or video, which Sift cannot store", async () => {
    const data = await newStoredChannel(client);
    const video = await client.channels.create({
      name: `${data.name}_video`,
      dataType: DataType.VIDEO,
    });
    const calc = await newCalculatedChannel(
      client,
      `return ${data.name} * 2`,
      uniqueName("sift_calc"),
    );
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    const check = (name: string) => ({ name: `Select ${name}` });
    await searchChooser(data.name);
    expect(await screen.findByRole("checkbox", check(data.name))).toBeTruthy();
    expect(screen.queryByRole("checkbox", check(video.name))).toBeNull();
    await searchChooser(calc.name);
    expect(await screen.findByText("No channels match")).toBeTruthy();
  });

  it("should disable Upload while the scan task queues the upload", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const data = await newStoredChannel(client);
    const rng = await createRange();
    await openModal(rng.name, rng.key);
    const { answered } = await fillAndUpload(scan, dev, data);
    expect(
      screen.getByRole("button", { name: /Upload/ }).getAttribute("aria-disabled"),
    ).toBe("true");
    await answered;
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should stay open and show why the scan task rejected an upload", async () => {
    const { rack, scan } = await createScanTask();
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const data = await newStoredChannel(client);
    const rng = await createRange();
    const statuses = await openModal(rng.name, rng.key);
    await fillAndUpload(scan, dev, data, {
      variant: "error",
      message: "Failed to upload to Sift",
      description: "range has no data",
    });
    expect(await screen.findByText("range has no data")).toBeTruthy();
    expect(screen.getByText(`Upload ${rng.name} to Sift`)).toBeTruthy();
    expect(statuses()).toEqual([]);
    // A retry that fails for another cause clears the earlier reason.
    await client.tasks.delete(scan.key);
    clickUpload();
    await waitFor(() =>
      expect(statuses().map((s) => s.message)).toContain("Failed to upload to Sift"),
    );
    expect(screen.queryByText("range has no data")).toBeNull();
    expect(screen.getByText(`Upload ${rng.name} to Sift`)).toBeTruthy();
  });
});
