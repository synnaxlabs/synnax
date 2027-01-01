// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { beforeEach, describe, expect, it, onTestFinished } from "vitest";

import { LabJack } from "@/feature/labjack";
import { NI } from "@/feature/ni";
import { PagerDuty } from "@/feature/pagerduty";
import { DataSaving } from "@/feature/task/dataSaving";
import { awaitCommand, createTaskStatus } from "@/platform/task/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const confirmDeploy = async () => true;

describe("DataSaving.useSet", () => {
  let wrapper: React.FC<PropsWithChildren>;
  let rack: { key: number; createTask: (...args: any[]) => Promise<any> };

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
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
      identifier: `lj_${id.create().slice(0, 8)}`,
    });
    return await createRunning(LabJack.Task.READ_TYPE, {
      device: device.key,
      dataSavingDisabled: true,
      channels,
    });
  };

  const setDataSaving = async (key: task.Key, dataSaving: boolean) => {
    const { result } = renderHook(() => DataSaving.useSet(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ keys: [key], dataSaving, confirmDeploy });
    });
    await waitFor(() => expect(result.current.variant).toEqual("success"));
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
      const { result } = renderHook(() => DataSaving.useSet(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          keys: [t.key],
          dataSaving: true,
          confirmDeploy,
        });
      });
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
    const { result } = renderHook(() => DataSaving.useSet(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({
        keys: [t.key],
        dataSaving: true,
        confirmDeploy,
      });
    });
    expect(result.current.status).toMatchObject({
      variant: "error",
      description: expect.stringMatching(
        new RegExp(`^Channel ${text.name} holds string`),
      ),
    });
    const { config } = await createTestClient().tasks.retrieve({ key: t.key });
    expect(config).toMatchObject({ dataSavingDisabled: false });
  });

  it("should restart the other tasks when the Core refuses one", async () => {
    const text = await client.channels.create({
      name: `text_${id.create()}`,
      dataType: DataType.STRING,
      virtual: true,
    });
    const entry = { type: "analog", key: "a", port: "AIN0" };
    const refused = await createRunningRead([{ ...entry, channel: text.key }]);
    const other = await createRunningRead([entry]);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => streamer.close());
    const { result } = renderHook(() => DataSaving.useSet(), { wrapper });
    const keys = [refused.key, other.key];
    await act(async () => {
      await result.current.updateAsync({ keys, dataSaving: true, confirmDeploy });
    });
    expect(result.current.status).toMatchObject({
      variant: "error",
      description: expect.stringContaining(`Channel ${text.name} holds string`),
    });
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
    const { result } = renderHook(() => DataSaving.useSet(), { wrapper });
    act(() =>
      result.current.update({ keys: [t.key], dataSaving: true, confirmDeploy }),
    );
    await waitFor(() =>
      expect(client.statuses.ownedBy(task.resourceID(t.key))?.message).toBe(
        "Waiting for the Driver to start",
      ),
    );
    await act(async () => await t.stop());
    await waitFor(() => expect(result.current.variant).toEqual("success"));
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
