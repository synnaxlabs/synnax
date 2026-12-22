// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, rack, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { NI } from "@/feature/ni";
import { createRunningRack, startRackHeartbeat } from "@/platform/device/testutil";
import {
  answerCommand,
  answerNextCommand,
  awaitCommand,
  createTaskStatus,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const createScanner = async (r: rack.Rack, config: { disabled?: boolean } = {}) =>
  await r.createTask({
    name: uniqueName("ni_scanner"),
    type: NI.Task.SCAN_TYPE,
    config: ni.scanConfigZ.parse(config),
  });

const createNIRackWithScanner = async () => {
  const r = await createRunningRack(client, "ni");
  const scanTask = await createScanner(r);
  await reportTaskRunning(client, scanTask);
  return { rack: r, scanTask };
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
  ni.scanConfigZ.parse((await client.tasks.retrieve(key)).config).disabled;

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

  it("should not start the scanner before the client holds the new config", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    const { toggle } = await renderToggle(r.key);
    const commands = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => commands.close());
    // The echo of a local Core comes too fast for a start to overtake it.
    const echo = Promise.withResolvers<void>();
    const settled = vi
      .spyOn(client.tasks, "settled")
      .mockImplementationOnce(async () => await echo.promise);
    const execute = vi.spyOn(client.tasks, "executeCommandSync");
    onTestFinished(() => {
      settled.mockRestore();
      execute.mockRestore();
    });
    await toggle();
    await waitFor(() => expect(settled).toHaveBeenCalledWith(scanTask.key));
    expect(execute).not.toHaveBeenCalled();
    echo.resolve();
    const cmd = await awaitCommand(commands, scanTask.key, "start");
    const { configHash } = await client.tasks.retrieve(scanTask.key);
    expect(cmd.configHash).toBe(configHash);
    await answerCommand(client, scanTask, cmd, {
      variant: "disabled",
      message: "Scanner disabled",
    });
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

  it("should say that the setting stays saved when it cannot go back", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    const { toggle, expectNotification } = await renderToggle(r.key);
    const commands = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => commands.close());
    await toggle();
    const cmd = await awaitCommand(commands, scanTask.key, "start");
    // The Core has no way to fail only the second save.
    const dispatch = vi
      .spyOn(client.tasks, "dispatch")
      .mockRejectedValueOnce(new Error("unreachable"));
    onTestFinished(() => dispatch.mockRestore());
    await answerCommand(client, scanTask, cmd, {
      variant: "error",
      message: "Failed to configure task",
      description: "NI-DAQmx not found",
    });
    await expectNotification({
      variant: "error",
      message: "Failed to toggle NI device scanner",
      description: expect.stringMatching(/it stays saved\..*NI-DAQmx not found/),
    });
    expect(await isDisabled(scanTask.key)).toBe(true);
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
      message: "Setting saved, but the Driver is not ready",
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

  it("should keep the setting when the Driver goes away before it answers", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    const { toggle, expectNotification } = await renderToggle(r.key);
    const commands = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => commands.close());
    await toggle();
    await awaitCommand(commands, scanTask.key, "start");
    await client.statuses.set({
      owner: rack.resourceID(r.key),
      variant: "warning",
      message: "Driver not running",
      details: { running: false },
    });
    await expectNotification({
      variant: "warning",
      message: "Setting saved, but the Driver did not answer",
      description: expect.stringContaining("Driver not running"),
    });
    expect(await isDisabled(scanTask.key)).toBe(true);
  });

  it("should turn on a scanner whose earlier start was lost", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    // The client covers the disabled status of the Driver with this warning.
    await client.statuses.set(
      createTaskStatus({
        owner: task.resourceID(scanTask.key),
        variant: "warning",
        message: "No response to the start command",
        details: { rack: r.key },
      }),
    );
    const { toggle, expectNotification } = await renderToggle(r.key);
    const { answered } = await answerNextCommand(client, scanTask, { type: "start" });
    await toggle();
    await answered;
    await expectNotification({
      variant: "success",
      message: "Enabled NI device scanning",
    });
    expect(await isDisabled(scanTask.key)).toBe(false);
  });

  it("should follow the saved setting of a scanner that was never deployed", async () => {
    const r = await createRunningRack(client, "ni");
    const scanTask = await createScanner(r);
    const { toggle, expectNotification } = await renderToggle(r.key);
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
