// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type rack, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { NI } from "@/feature/ni";
import { createRunningRack, startRackHeartbeat } from "@/platform/device/testutil";
import {
  answerNextCommand,
  createTaskStatus,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const createScanner = async (r: rack.Rack, config: { disabled?: boolean } = {}) =>
  await r.createTask(
    {
      name: uniqueName("ni_scanner"),
      type: NI.Task.SCAN_TYPE,
      config: ni.scanConfigZ.parse(config),
    },
    NI.Task.SCAN_SCHEMAS,
  );

const createNIRackWithScanner = async () => {
  const r = await createRunningRack(client, "ni");
  return { rack: r, scanTask: await createScanner(r) };
};

const renderToggle = async (rackKey: rack.Key) => {
  const { wrapper } = await createConsoleWrapper({ client });
  const { result } = renderHook(
    () => ({
      toggle: NI.Task.useToggleScanner(rackKey),
      notifications: Status.useNotifications(),
    }),
    { wrapper },
  );
  return {
    toggle: async () => await act(async () => result.current.toggle()),
    expectNotification: async (expected: object) =>
      await waitFor(() =>
        expect(result.current.notifications.statuses).toContainEqual(
          expect.objectContaining(expected),
        ),
      ),
  };
};

const isDisabled = async (key: task.Key): Promise<boolean> =>
  (await client.tasks.retrieve({ key, schemas: NI.Task.SCAN_SCHEMAS })).config.disabled;

describe("useToggleScanner", () => {
  it("should start the scanner with each new setting", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    const { scanTask: other } = await createNIRackWithScanner();
    const { toggle, expectNotification } = await renderToggle(r.key);
    const off = await answerNextCommand(client, scanTask, {
      type: "start",
      variant: "disabled",
      message: "Scanner disabled",
    });
    await toggle();
    await off.answered;
    await expectNotification({
      variant: "success",
      message: "Disabled NI device scanning",
    });
    expect(await isDisabled(scanTask.key)).toBe(true);
    const on = await answerNextCommand(client, scanTask, { type: "start" });
    await toggle();
    await on.answered;
    await expectNotification({
      variant: "success",
      message: "Enabled NI device scanning",
    });
    expect(await isDisabled(scanTask.key)).toBe(false);
    expect(await isDisabled(other.key)).toBe(false);
  });

  it("should put the setting back and say why when the start fails", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    const { toggle, expectNotification } = await renderToggle(r.key);
    const { answered } = await answerNextCommand(client, scanTask, {
      type: "start",
      variant: "error",
      message: "Failed to configure task",
      description: "NI-DAQmx not found",
    });
    await toggle();
    await answered;
    await expectNotification({
      variant: "error",
      message: "Failed to toggle NI device scanner",
      description: expect.stringContaining("Failed to configure task"),
    });
    expect(await isDisabled(scanTask.key)).toBe(false);
  });

  it("should keep the setting when the Driver is away, and apply it once back", async () => {
    const r = await client.racks.create({
      name: uniqueName("ni_rack"),
      integrations: ["ni"],
    });
    const scanTask = await createScanner(r);
    const { toggle, expectNotification } = await renderToggle(r.key);
    await toggle();
    await expectNotification({
      variant: "warning",
      message: "Setting saved, but the Driver did not take it",
    });
    expect(await isDisabled(scanTask.key)).toBe(true);
    // The Driver comes back, and the scanner never stopped.
    onTestFinished(await startRackHeartbeat(client, r));
    await reportTaskRunning(client, scanTask);
    const { answered } = await answerNextCommand(client, scanTask, {
      type: "start",
      variant: "disabled",
      message: "Scanner disabled",
    });
    await toggle();
    await answered;
    await expectNotification({
      variant: "success",
      message: "Disabled NI device scanning",
    });
    expect(await isDisabled(scanTask.key)).toBe(true);
  });

  it("should turn on a scanner whose earlier start was lost", async () => {
    const r = await client.racks.create({
      name: uniqueName("ni_rack"),
      integrations: ["ni"],
    });
    const scanTask = await createScanner(r, { disabled: true });
    const statusKey = id.create();
    const reportDisabled = async () =>
      await client.statuses.set(
        createTaskStatus({
          key: statusKey,
          owner: task.resourceID(scanTask.key),
          variant: "disabled",
          message: "Scanner disabled",
          details: { rack: r.key },
        }),
      );
    await reportDisabled();
    const { toggle, expectNotification } = await renderToggle(r.key);
    await toggle();
    await waitFor(async () => expect(await isDisabled(scanTask.key)).toBe(false));
    onTestFinished(await startRackHeartbeat(client, r));
    await reportDisabled();
    // The client covers the status of the Driver with its own warning.
    await waitFor(async () => {
      const { status } = await client.tasks.retrieve({
        key: scanTask.key,
        includeStatus: true,
      });
      expect(status?.message).toBe("No response to the start command");
    });
    const { answered } = await answerNextCommand(client, scanTask, { type: "start" });
    await toggle();
    await answered;
    await expectNotification({
      variant: "success",
      message: "Enabled NI device scanning",
    });
    expect(await isDisabled(scanTask.key)).toBe(false);
  });

  it("should follow the saved setting while the Driver is away", async () => {
    const r = await client.racks.create({
      name: uniqueName("ni_rack"),
      integrations: ["ni"],
    });
    const scanTask = await createScanner(r, { disabled: true });
    await reportTaskRunning(client, scanTask);
    const { toggle } = await renderToggle(r.key);
    await toggle();
    await waitFor(async () => expect(await isDisabled(scanTask.key)).toBe(false));
  });
});
