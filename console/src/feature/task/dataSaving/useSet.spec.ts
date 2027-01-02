// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { beforeEach, describe, expect, it, onTestFinished } from "vitest";

import { LabJack } from "@/feature/labjack";
import { NI } from "@/feature/ni";
import { PagerDuty } from "@/feature/pagerduty";
import { DataSaving } from "@/feature/task/dataSaving";
import { awaitCommand, createTaskStatus } from "@/platform/task/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

describe("DataSaving.useSet", () => {
  let wrapper: React.FC<PropsWithChildren>;
  let rack: { key: number; createTask: (...args: any[]) => Promise<any> };

  beforeEach(async () => {
    ({ wrapper } = await createConsoleWrapper({ client }));
    rack = await client.racks.create({ name: `test-rack-${id.create()}` });
  });

  const createRunning = async (type: string, config: object): Promise<task.Task> => {
    const t = await rack.createTask({ name: `running ${id.create()}`, type, config });
    await client.statuses.set(
      createTaskStatus({
        owner: task.resourceID(t.key),
        details: { running: true, configHash: t.configHash, rack: t.rack },
      }),
    );
    return t;
  };

  const createRunningRead = async (channels: object[]): Promise<task.Task> => {
    const device = await client.labjack.devices.create({
      rack: rack.key,
      name: `LabJack ${id.create()}`,
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: `lj_${id.create().slice(0, 8).toLowerCase()}`,
    });
    return await createRunning(LabJack.Task.READ_TYPE, {
      device: device.key,
      dataSavingDisabled: true,
      channels,
    });
  };

  const renderSet = () =>
    renderHook(
      () => ({ set: DataSaving.useSet(), notices: Status.useNotifications().statuses }),
      { wrapper },
    ).result;

  const setDataSaving = async (key: task.Key, dataSaving: boolean) => {
    const result = renderSet();
    await act(async () => {
      expect(await result.current.set({ keys: [key], dataSaving })).toBe(true);
    });
    return await client.tasks.retrieve(key);
  };

  it("should enable data saving on a task with the field in config", async () => {
    const t = await rack.createTask({
      name: `read-task ${id.create()}`,
      type: NI.Task.ANALOG_READ_TYPE,
      config: { dataSavingDisabled: true, sampleRate: 100 },
    });

    const updated = await setDataSaving(t.key, true);
    expect(updated.config).toMatchObject({
      dataSavingDisabled: false,
      sampleRate: 100,
    });
  });

  it("should disable data saving on a task with the field in config", async () => {
    const t = await rack.createTask({
      name: `read-task ${id.create()}`,
      type: NI.Task.ANALOG_READ_TYPE,
      config: { dataSavingDisabled: false, sampleRate: 100 },
    });

    const updated = await setDataSaving(t.key, false);
    expect(updated.config).toMatchObject({
      dataSavingDisabled: true,
      sampleRate: 100,
    });
  });

  it("should restart a running task with the config hash of the edit", async () => {
    const t = await createRunning(NI.Task.ANALOG_READ_TYPE, {
      dataSavingDisabled: true,
      sampleRate: 100,
    });
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await setDataSaving(t.key, true);
      const cmd = await awaitCommand(streamer, t.key, "start");
      const updated = await createTestClient().tasks.retrieve({ key: t.key });
      expect(updated.configHash).not.toEqual(t.configHash);
      expect(cmd.configHash).toEqual(updated.configHash);
    } finally {
      streamer.close();
    }
  });

  it("should deploy a running task before it restarts", async () => {
    const t = await createRunningRead([{ type: "analog", key: "a", port: "AIN0" }]);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await setDataSaving(t.key, true);
      const cmd = await awaitCommand(streamer, t.key, "start");
      const deployed = await createTestClient().tasks.retrieve({ key: t.key });
      expect(deployed.config).toMatchObject({
        dataSavingDisabled: false,
        channels: [{ port: "AIN0", channel: expect.toSatisfy((key) => key > 0) }],
      });
      expect(cmd.configHash).toEqual(deployed.configHash);
    } finally {
      streamer.close();
    }
  });

  it("should save the setting and say why the Core refuses the deploy", async () => {
    const text = await client.channels.create({
      name: `text_${id.create()}`,
      dataType: DataType.STRING,
      virtual: true,
    });
    const t = await createRunningRead([
      { type: "analog", key: "a", port: "AIN0", channel: text.key },
    ]);
    const result = renderSet();
    await act(async () => {
      await result.current.set({ keys: [t.key], dataSaving: true });
    });
    expect(result.current.notices).toMatchObject([
      {
        variant: "error",
        description: expect.stringMatching(
          new RegExp(`^Channel ${text.handle} holds string`),
        ),
      },
    ]);
    const { config } = await createTestClient().tasks.retrieve({ key: t.key });
    expect(config).toMatchObject({ dataSavingDisabled: false });
  });

  it("should restart the other tasks, and say why the Core refuses each one", async () => {
    const entry = { type: "analog", key: "a", port: "AIN0" };
    const texts = await client.channels.create(
      [1, 2].map(() => ({
        name: `text_${id.create()}`,
        dataType: DataType.STRING,
        virtual: true,
      })),
    );
    const refused = await Promise.all(
      texts.map(
        async ({ key }) => await createRunningRead([{ ...entry, channel: key }]),
      ),
    );
    const other = await createRunningRead([entry]);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => streamer.close());
    const result = renderSet();
    const keys = [...refused, other].map(({ key }) => key);
    await act(async () => {
      expect(await result.current.set({ keys, dataSaving: true })).toBe(false);
    });
    expect(result.current.notices).toHaveLength(1);
    for (const { handle } of texts)
      expect(result.current.notices[0].description).toContain(
        `Channel ${handle} holds string`,
      );
    await awaitCommand(streamer, other.key, "start");
  });

  it("should save the setting when a stop replaces the restart", async () => {
    const t = await createRunning(NI.Task.ANALOG_READ_TYPE, {
      dataSavingDisabled: true,
      sampleRate: 100,
    });
    await client.statuses.set({
      owner: { type: "rack", key: rack.key.toString() },
      name: "Rack Status",
      variant: "loading",
      message: "Driver is starting",
      details: { running: false },
    });
    const result = renderSet();
    let saved = Promise.resolve(false);
    act(() => {
      saved = result.current.set({ keys: [t.key], dataSaving: true });
    });
    await waitFor(() =>
      expect(client.statuses.ownedBy(task.resourceID(t.key))?.message).toBe(
        "Waiting for the Driver to start",
      ),
    );
    await act(async () => await t.stop());
    await expect(saved).resolves.toBe(true);
  });

  it("should skip tasks without the field in config", async () => {
    const alertTask = await rack.createTask({
      name: `alert-task ${id.create()}`,
      type: PagerDuty.Task.ALERT_TYPE,
      config: {},
    });

    const updated = await setDataSaving(alertTask.key, true);
    expect(updated.config).not.toHaveProperty("dataSavingDisabled");
  });

  it("should skip tasks already at the desired dataSaving value", async () => {
    const t = await rack.createTask({
      name: `already-enabled ${id.create()}`,
      type: NI.Task.ANALOG_READ_TYPE,
      config: { dataSavingDisabled: false },
    });

    const updated = await setDataSaving(t.key, true);
    expect(updated.config).toMatchObject({ dataSavingDisabled: false });
  });
});
