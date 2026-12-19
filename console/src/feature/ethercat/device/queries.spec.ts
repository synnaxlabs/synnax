// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type ethercat,
  NotFoundError,
  rack as clientRack,
  task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { caseconv, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  CONTROL_ENTRY,
  createBusSlave,
  createIdentifier,
  createMaster,
  createReachedStatus,
  STATUS_ENTRY,
} from "@/feature/ethercat/testutil";
import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import {
  answerCommand,
  answerCommandsUntil,
  type CommandAnswer,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const masters = new Map<string, Promise<ethercat.master.Master>>();

/** Creates a slave on the bus of the network of the rack, one master per network. */
const createSlaveDevice = async (
  rackKey: number,
  {
    network = "eth0",
    ...overrides
  }: Partial<ethercat.slave.New> & { network?: string } = {},
): Promise<ethercat.slave.Slave> => {
  const id = `${rackKey}/${network}`;
  let master = masters.get(id);
  if (master == null) {
    master = createMaster(client, rackKey);
    masters.set(id, master);
  }
  return await createBusSlave(client, await master, overrides);
};

const retrieveSlave = async (key: ethercat.slave.Key): Promise<ethercat.slave.Slave> =>
  await client.ethercat.slaves.retrieve({ key });

let wrapper: React.FC<PropsWithChildren>;
let rack: { key: number };

beforeEach(async () => {
  wrapper = await createAsyncSynnaxWrapper({ client });
  rack = await client.racks.create({ name: uniqueName("test-ethercat-rack") });
});

describe("useToggleEnabled", () => {
  const toggle = async (keys: ethercat.slave.Key[], enabled: boolean) => {
    const { result } = renderHook(() => EtherCAT.Device.useToggleEnabled(), {
      wrapper,
    });
    await act(async () => {
      await result.current.updateAsync({ keys, enabled });
    });
  };

  it("should disable a slave and keep its other fields", async () => {
    const slave = await createSlaveDevice(rack.key, { name: "Toggle Test Device" });
    await toggle([slave.key], false);
    expect(await retrieveSlave(slave.key)).toMatchObject({
      name: "Toggle Test Device",
      identifier: slave.identifier,
      master: slave.master,
      disabled: true,
    });
  });

  it("should enable a disabled slave", async () => {
    const slave = await createSlaveDevice(rack.key, { disabled: true });
    await toggle([slave.key], true);
    expect((await retrieveSlave(slave.key)).disabled).toBe(false);
  });

  it("should give several slaves the same value", async () => {
    const first = await createSlaveDevice(rack.key);
    const second = await createSlaveDevice(rack.key, { disabled: true });
    await toggle([first.key, second.key], true);
    expect((await retrieveSlave(first.key)).disabled).toBe(false);
    expect((await retrieveSlave(second.key)).disabled).toBe(false);
  });
});

const createReadTask = async (r: clientRack.Rack, device: string) =>
  await r.createTask({
    name: uniqueName("ecat_read"),
    type: EtherCAT.Task.READ_TYPE,
    config: EtherCAT.Task.READ_SCHEMAS.config.parse({
      channels: [EtherCAT.Task.createEntryReadChannel(device, STATUS_ENTRY)],
    }),
  });

describe("useRestartTasks", () => {
  it("should succeed when a task fails to start", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const read = await createReadTask(r, slave.key);
    await reportTaskRunning(client, read);
    const driver = await answerCommandsUntil(client, [read], "start", {
      start: { variant: "error", message: "Failed to start task" },
    });
    const { result } = renderHook(() => EtherCAT.Device.useRestartTasks(), {
      wrapper,
    });
    await act(async () => {
      expect(
        await result.current.updateAsync({ rack: r.key, master: slave.master }),
      ).toBe(true);
    });
    expect((await driver.answered).map((c) => c.type)).toEqual(["stop", "start"]);
  });
});

describe("useSetStandalone", () => {
  it("should stop the running tasks on the bus of the slave, then switch it", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const neighbor = await createSlaveDevice(r.key, { network: "eth0" });
    const elsewhere = await createSlaveDevice(r.key, { network: "eth1" });
    const readHere = await createReadTask(r, neighbor.key);
    const writeHere = await r.createTask({
      name: uniqueName("ecat_write"),
      type: EtherCAT.Task.WRITE_TYPE,
      config: EtherCAT.Task.WRITE_SCHEMAS.config.parse({
        channels: [EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)],
      }),
    });
    const readElsewhere = await createReadTask(r, elsewhere.key);
    const stoppedHere = await createReadTask(r, neighbor.key);
    const scan = await r.createTask({
      name: uniqueName("ecat_scan"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    for (const tsk of [readHere, writeHere, readElsewhere])
      await reportTaskRunning(client, tsk);
    const driver = await answerCommandsUntil(
      client,
      [readHere, writeHere, readElsewhere, stoppedHere, scan],
      "set_standalone",
    );
    const { result } = renderHook(() => EtherCAT.Device.useSetStandalone(), {
      wrapper,
    });
    await act(async () => {
      await result.current.updateAsync({ slave });
    });
    const commands = await driver.answered;
    const stopped = commands.filter((c) => c.type === "stop").map((c) => c.task);
    expect(stopped.sort()).toEqual([readHere.key, writeHere.key].sort());
    expect(commands).toHaveLength(3);
    expect(commands[2]).toMatchObject({
      task: scan.key,
      type: "set_standalone",
      args: { device: slave.key },
    });
  });

  /**
   * Runs a read task on the network of a slave, then switches the slave while the
   * Driver gives answers. Resolves with the commands in the order they arrive.
   */
  const switchWithAnswers = async (
    answers: Record<string, Omit<CommandAnswer, "type">>,
  ): Promise<{ commands: string[]; switched: boolean }> => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const read = await createReadTask(r, slave.key);
    const scan = await r.createTask({
      name: uniqueName("ecat_scan"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    await reportTaskRunning(client, read);
    const driver = await answerCommandsUntil(client, [read, scan], "start", answers);
    const { result } = renderHook(() => EtherCAT.Device.useSetStandalone(), {
      wrapper,
    });
    let switched = true;
    await act(async () => {
      switched = await result.current.updateAsync({ slave });
    });
    const names = new Map([
      [read.key, "read"],
      [scan.key, "scan"],
    ]);
    const commands = (await driver.answered).map(
      (c) => `${names.get(c.task)} ${c.type}`,
    );
    return { commands, switched };
  };

  it("should scan for devices after a switch, so the device shows it at once", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const scan = await r.createTask({
      name: uniqueName("ecat_scan"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    const driver = await answerCommandsUntil(client, [scan], "scan");
    const { result } = renderHook(() => EtherCAT.Device.useSetStandalone(), {
      wrapper,
    });
    await act(async () => {
      await result.current.updateAsync({ slave });
    });
    const commands = await driver.answered;
    expect(commands.map((c) => c.type)).toEqual(["set_standalone", "scan"]);
  });

  it("should tell the user to start the stopped tasks again after a switch", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const read = await createReadTask(r, slave.key);
    const scan = await r.createTask({
      name: uniqueName("ecat_scan"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    await reportTaskRunning(client, read);
    const driver = await answerCommandsUntil(client, [read, scan], "set_standalone", {
      set_standalone: {
        message: "Switched the card to Synnax only",
        description: "The device in slot 1 runs Synnax only now.",
      },
    });
    let answer: task.Status | undefined;
    const { result } = renderHook(
      () =>
        EtherCAT.Device.useSetStandalone({
          afterSuccess: ({ data }) => {
            answer = data.answer;
          },
        }),
      { wrapper },
    );
    await act(async () => {
      await result.current.updateAsync({ slave });
    });
    await driver.answered;
    expect(answer?.description).toEqual(
      "The device in slot 1 runs Synnax only now. Start your tasks again.",
    );
  });

  it("should start the stopped tasks again when the switch fails", async () => {
    const result = await switchWithAnswers({
      set_standalone: { variant: "error", message: "Slave 3 refused the switch" },
    });
    expect(result).toEqual({
      commands: ["read stop", "scan set_standalone", "read start"],
      switched: false,
    });
  });

  it("should start the tasks again when a stop fails", async () => {
    const result = await switchWithAnswers({
      stop: { variant: "error", message: "Failed to stop" },
    });
    expect(result).toEqual({ commands: ["read stop", "read start"], switched: false });
  });

  it("should keep the tasks stopped when the Driver gives no answer to the switch", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const slave = await createSlaveDevice(r.key, { network: "eth0" });
    const read = await createReadTask(r, slave.key);
    const scan = await r.createTask({
      name: uniqueName("ecat_scan"),
      type: EtherCAT.Device.HARDWARE.scanType,
      config: {},
    });
    await reportTaskRunning(client, read);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    const types: string[] = [];
    const driver = (async () => {
      try {
        for (;;) {
          const frame = await streamer.read();
          for (const sample of frame.get(task.COMMAND_CHANNEL_NAME)) {
            const cmd = task.commandZ.parse(caseconv.snakeToCamel(sample));
            if (cmd.task !== read.key && cmd.task !== scan.key) continue;
            types.push(cmd.type);
            if (cmd.type === "stop") await answerCommand(client, read, cmd);
            // The Driver goes down during the switch, so the switch gets no answer.
            if (cmd.type === "set_standalone")
              await client.statuses.set({
                owner: clientRack.resourceID(r.key),
                name: "Rack Status",
                variant: "error",
                message: "Driver not running",
                time: TimeStamp.now(),
                details: { running: false },
              });
            if (cmd.type === "end") return;
          }
        }
      } finally {
        streamer.close();
      }
    })();
    const { result } = renderHook(() => EtherCAT.Device.useSetStandalone(), {
      wrapper,
    });
    let switched = true;
    await act(async () => {
      switched = await result.current.updateAsync({ slave });
    });
    await client.tasks.executeCommand({ task: read.key, type: "end" });
    await driver;
    expect(switched).toBe(false);
    expect(types).toEqual(["stop", "set_standalone", "end"]);
  });
});

describe("useReplace", () => {
  /** Creates a configured slave that the last scan did not find on the bus. */
  const createOld = async (
    r: clientRack.Rack,
    overrides: Partial<ethercat.slave.New> = {},
  ): Promise<ethercat.slave.Slave> => {
    const master = await createMaster(client, r.key);
    return await client.ethercat.slaves.create({
      rack: r.key,
      master: master.key,
      name: uniqueName("ecat_old"),
      vendorId: 2,
      productCode: 203304018,
      revision: 1,
      identifier: createIdentifier(),
      ...overrides,
    });
  };

  /** Creates a new, connected, unconfigured slave on the bus of the old slave. */
  const createNew = async (
    old: ethercat.slave.Slave,
    overrides: Partial<ethercat.slave.New> = {},
  ): Promise<ethercat.slave.Slave> => {
    const master = await client.ethercat.masters.retrieve({ key: old.master });
    const slave = await createBusSlave(client, master, {
      identifier: "",
      ...overrides,
    });
    await createReachedStatus(client, slave);
    return slave;
  };

  it("should give the old slave the module of the new slave, then delete the new slave", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const old = await createOld(r, {
      name: "Thermocouples",
      identifier: "tc",
      serial: 0,
      switchedAt: TimeStamp.seconds(5),
    });
    const slave = await createNew(old, { serial: 77 });
    const { result } = renderHook(() => EtherCAT.Device.useReplace(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ old: old.key, slave: slave.key });
    });
    const kept = await retrieveSlave(old.key);
    expect(kept).toMatchObject({
      name: "Thermocouples",
      identifier: "tc",
      master: slave.master,
      serial: 77,
    });
    expect(kept.switchedAt).toBeUndefined();
    const master = await client.ethercat.masters.retrieve({ key: slave.master });
    expect(master.slaves).toEqual([old.key]);
    await expect(retrieveSlave(slave.key)).rejects.toThrow(NotFoundError);
  });

  it("should stop the running tasks on the bus of the old slave and leave them stopped", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const old = await createOld(r);
    const neighbor = await createBusSlave(
      client,
      await client.ethercat.masters.retrieve({ key: old.master }),
    );
    const slave = await createNew(old);
    const read = await createReadTask(r, neighbor.key);
    await reportTaskRunning(client, read);
    const driver = await answerCommandsUntil(client, [read], "stop");
    let stopped: task.Key[] = [];
    const { result } = renderHook(
      () =>
        EtherCAT.Device.useReplace({
          afterSuccess: ({ data }) => {
            stopped = data.stopped.map((t) => t.key);
          },
        }),
      { wrapper },
    );
    await act(async () => {
      expect(await result.current.updateAsync({ old: old.key, slave: slave.key })).toBe(
        true,
      );
    });
    expect((await driver.answered).map((c) => c.type)).toEqual(["stop"]);
    expect(stopped).toEqual([read.key]);
  });

  it("should change neither slave when a task fails to stop", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const old = await createOld(r);
    const slave = await createNew(old, { serial: 77 });
    const read = await createReadTask(r, old.key);
    await reportTaskRunning(client, read);
    const driver = await answerCommandsUntil(client, [read], "start", {
      stop: { variant: "error", message: "Failed to stop" },
    });
    const { result } = renderHook(() => EtherCAT.Device.useReplace(), { wrapper });
    await act(async () => {
      expect(await result.current.updateAsync({ old: old.key, slave: slave.key })).toBe(
        false,
      );
    });
    expect((await driver.answered).map((c) => c.type)).toEqual(["stop", "start"]);
    expect((await retrieveSlave(old.key)).serial).toEqual(old.serial);
    expect((await retrieveSlave(slave.key)).key).toEqual(slave.key);
  });

  it("should change neither slave when the old module is back on the bus", async () => {
    const r = await client.racks.create({ name: uniqueName("ecat_rack") });
    const old = await createOld(r);
    const slave = await createNew(old, { serial: 77 });
    await createReachedStatus(client, old);
    const { result } = renderHook(() => EtherCAT.Device.useReplace(), { wrapper });
    await act(async () => {
      expect(await result.current.updateAsync({ old: old.key, slave: slave.key })).toBe(
        false,
      );
    });
    expect((await retrieveSlave(old.key)).serial).toEqual(old.serial);
    expect((await retrieveSlave(slave.key)).key).toEqual(slave.key);
  });
});

describe("useConfigureMany", () => {
  it("should give each new slave a free identifier from its name", async () => {
    const master = await createMaster(client, rack.key);
    const name = createIdentifier();
    const first = await createBusSlave(client, master, { name, identifier: "" });
    const second = await createBusSlave(client, master, { name, identifier: "" });
    const configured = await createBusSlave(client, master, { identifier: "kept" });
    const analytics = createTestSink();
    const { result } = renderHook(() => EtherCAT.Device.useConfigureMany(), {
      wrapper: wrapWithSink(wrapper, analytics),
    });
    await act(async () => {
      expect(
        await result.current.updateAsync({
          keys: [first.key, second.key, configured.key],
        }),
      ).toBe(true);
    });
    const saved = await client.ethercat.slaves.retrieve([
      first.key,
      second.key,
      configured.key,
    ]);
    const [a, b, kept] = saved.map((s) => s.identifier);
    expect(a).not.toBe("");
    expect(b).not.toBe("");
    expect(b).not.toBe(a);
    expect(kept).toBe("kept");
    expect(analytics.capture.mock.calls).toEqual([
      ["device_configured", { make: EtherCAT.Device.MAKE }],
      ["device_configured", { make: EtherCAT.Device.MAKE }],
    ]);
  });
});
