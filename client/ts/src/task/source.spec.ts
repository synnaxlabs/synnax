// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, errors, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import type { channel } from "@/channel";
import { MultipleFoundError, NotFoundError, PathError } from "@/index";
import { labjack } from "@/labjack";
import type { project } from "@/project";
import type { rack } from "@/rack";
import { task } from "@/task";
import { createTestClient, startRackHeartbeat } from "@/testutil";

const client = createTestClient();

describe("changeSource", () => {
  let r: rack.Rack;
  beforeAll(async () => {
    r = await client.racks.create({ name: uniqueName("ports") });
  });

  const createDevice = async (): Promise<labjack.device.Device> =>
    await client.labjack.devices.create({
      rack: r.key,
      name: uniqueName("T7"),
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
    });

  const createChannels = async (
    count: number,
    dataType: DataType = DataType.FLOAT32,
  ): Promise<channel.Channel[]> =>
    await client.channels.create(
      Array.from({ length: count }, () => ({
        name: uniqueName("c").replaceAll("-", "_"),
        dataType,
        virtual: true,
      })),
    );

  /** Creates a task that reads the channels from AIN0, AIN1, and so on. */
  const createRead = async (
    device: labjack.device.Key,
    channels: channel.Channel[],
    project?: project.Key,
  ): Promise<task.Task> =>
    await client.tasks.create({
      name: uniqueName("read"),
      project,
      type: "labjack_read",
      config: {
        device,
        channels: channels.map(({ key }, i) => ({
          key: `${i}`,
          type: "analog",
          port: `AIN${i}`,
          channel: key,
        })),
      },
    });

  const ports = async (key: task.Key): Promise<string[]> => {
    const { config } = await client.tasks.retrieve(key);
    const { channels } = config as { channels: { port: string }[] };
    return channels.map(({ port }) => port);
  };

  const setRunning = async (
    key: task.Key,
    running: boolean,
    cmd?: string,
  ): Promise<void> => {
    await client.statuses.set({
      owner: task.resourceID(key),
      name: "Task status",
      variant: "success",
      message: running ? "Running" : "Stopped",
      time: TimeStamp.now(),
      details: { running, cmd, data: {} },
    });
  };

  /**
   * Answers the next count commands to the tasks as a Driver does, while act runs.
   * @returns the task and the type of each command.
   */
  const drive = async (
    tasks: task.Key[],
    count: number,
    act: () => Promise<unknown>,
    onCommand?: () => Promise<void>,
  ): Promise<[task.Key, string][]> => {
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    const sent: [task.Key, string][] = [];
    const answer = async (): Promise<void> => {
      while (sent.length < count)
        for (const raw of (await streamer.read())
          .get(task.COMMAND_CHANNEL_NAME)
          .toStrings()) {
          const cmd = task.commandZ.parse(JSON.parse(raw));
          if (!tasks.includes(cmd.task)) continue;
          sent.push([cmd.task, cmd.type]);
          await onCommand?.();
          await setRunning(cmd.task, cmd.type === "start", cmd.key);
        }
    };
    try {
      await Promise.all([answer(), act()]);
    } finally {
      streamer.close();
    }
    return sent;
  };

  it("should change the source of a channel and cache the task", async () => {
    const device = await createDevice();
    const [a, b] = await createChannels(2);
    const { key, name } = await createRead(device.key, [a, b]);
    const spot = {
      device: labjack.device.resourceID(device.key),
      deviceName: device.name,
      task: key,
    };
    expect(await client.tasks.changeSource({ channel: a.name, address: 9 })).toEqual({
      moved: [
        {
          channels: [a.key],
          from: { ...spot, address: "AIN0", taskName: name },
          to: { ...spot, address: "AIN9", taskName: name },
        },
      ],
      created: [],
      emptied: [],
      needs: [],
      stop: [],
      deploy: [],
      allOff: [],
      adjusted: [],
      clearedTares: [],
    });
    expect(await ports(key)).toEqual(["AIN9", "AIN1"]);
  });

  it("should read a path in the project of the options", async () => {
    const name = uniqueName("c").replaceAll("-", "_");
    const projects = await client.projects.create([
      { name: uniqueName("stand") },
      { name: uniqueName("stand") },
    ]);
    const [, ch] = await client.channels.create(
      projects.map(({ key: project }) => ({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        project,
      })),
    );
    const device = await createDevice();
    const { key } = await createRead(device.key, [ch], projects[1].key);
    const change = { channel: name, address: 9 };
    await expect(client.tasks.changeSource(change)).rejects.toThrow(MultipleFoundError);
    await client.tasks.changeSource(change, { project: projects[1].name });
    expect(await ports(key)).toEqual(["AIN9"]);
  });

  it("should change nothing in a dry run", async () => {
    const [a] = await createChannels(1);
    const { key } = await createRead((await createDevice()).key, [a]);
    const change = { channel: a.key, address: "AIN9" };
    const planned = await client.tasks.changeSource(change, { dryRun: true });
    expect(await ports(key)).toEqual(["AIN0"]);
    expect(await client.tasks.changeSource(change)).toEqual(planned);
  });

  it("should refuse an address in use, or swap the two channels", async () => {
    const [a, b] = await createChannels(2);
    const { key } = await createRead((await createDevice()).key, [a, b]);
    const change = { channel: a.key, address: "AIN1" };
    await expect(client.tasks.changeSource(change)).rejects.toSatisfy(
      (e) =>
        PathError.matches(e) &&
        e.path.join(".") === "changes.0.to" &&
        e.message.includes(`AIN1 is taken by ${b.name}`),
    );
    const { moved } = await client.tasks.changeSource(change, { swap: true });
    expect(moved.map(({ channels }) => channels)).toEqual([[a.key], [b.key]]);
    expect(await ports(key)).toEqual(["AIN1", "AIN0"]);
  });

  it("should let channels take the places of each other", async () => {
    const [a, b] = await createChannels(2);
    const { key } = await createRead((await createDevice()).key, [a, b]);
    await client.tasks.changeSource([
      { channel: a.key, address: 1 },
      { channel: b.key, address: 0 },
    ]);
    expect(await ports(key)).toEqual(["AIN1", "AIN0"]);
  });

  it.each(["key", "name"] as const)(
    "should make a task on the device with a %s",
    async (by) => {
      const [a, b] = await createChannels(2);
      const { key } = await createRead((await createDevice()).key, [a, b]);
      const other = await createDevice();
      const res = await client.tasks.changeSource({
        channel: a.key,
        address: 4,
        device: other[by],
      });
      expect(res.created).toHaveLength(1);
      expect(res.moved[0].to.taskName).toBe(other.name);
      expect(await ports(res.created[0])).toEqual(["AIN4"]);
      expect(await ports(key)).toEqual(["AIN1"]);
    },
  );

  it("should ask for the address that a channel leaves when it has two", async () => {
    const [state, a, b] = await createChannels(3);
    const { key: device } = await createDevice();
    const write = async (port: string, command: channel.Channel) =>
      await client.tasks.create({
        name: uniqueName("write"),
        type: "labjack_write",
        config: {
          device,
          channels: [
            {
              key: "0",
              type: "digital",
              port,
              cmdChannel: command.key,
              stateChannel: state.key,
            },
          ],
        },
      });
    const { key } = await write("DIO4", a);
    await write("DIO5", b);
    const change = { channel: state.key, address: 7 };
    await expect(client.tasks.changeSource(change)).rejects.toThrow(
      "at several addresses",
    );
    await client.tasks.changeSource({ ...change, from: { address: "DIO4" } });
    expect(await ports(key)).toEqual(["DIO7"]);
  });

  it("should take the device that a channel leaves", async () => {
    const [a] = await createChannels(1);
    const [left, right] = [await createDevice(), await createDevice()];
    const { key: stays } = await createRead(left.key, [a]);
    const { key: moves } = await createRead(right.key, [a]);
    const change = { channel: a.key, address: 7 };
    await expect(client.tasks.changeSource(change)).rejects.toThrow(
      "at several addresses",
    );
    await client.tasks.changeSource({ ...change, from: { device: right.name } });
    expect(await ports(stays)).toEqual(["AIN0"]);
    expect(await ports(moves)).toEqual(["AIN7"]);
  });

  it("should stop a running task with no channels left, then start the other", async () => {
    // The Core marks a rack with no heartbeat as down, which ends the wait for a reply.
    onTestFinished(await startRackHeartbeat(client, r));
    const [a, b] = await createChannels(2);
    const old = await createRead((await createDevice()).key, [a]);
    const other = await createDevice();
    const next = await createRead(other.key, [b]);
    await setRunning(old.key, true);
    const sent = await drive(
      [old.key, next.key],
      2,
      async () =>
        await client.tasks.changeSource(
          { channel: a.key, address: 4, device: other.name },
          { deploy: true },
        ),
    );
    expect(sent).toEqual([
      [old.key, "stop"],
      [next.key, "start"],
    ]);
  });

  it("should deploy a task before it starts it", async () => {
    const [ch] = await createChannels(1, DataType.INT32);
    const { key } = await createRead((await createDevice()).key, [ch]);
    await setRunning(key, true);
    const types: string[] = [];
    await drive(
      [key],
      1,
      async () =>
        await client.tasks.changeSource(
          { channel: ch.key, address: 4 },
          { deploy: true },
        ),
      async () => {
        const { dataType } = await createTestClient().channels.retrieve(ch.key);
        types.push(dataType.toString());
      },
    );
    expect(types).toEqual(["float32"]);
  });

  it("should stop no task when the Core refuses a deploy", async () => {
    const [ch] = await createChannels(1);
    const [text] = await createChannels(1, DataType.STRING);
    const old = await createRead((await createDevice()).key, [ch]);
    const other = await createDevice();
    const next = await createRead(other.key, [text]);
    await setRunning(old.key, true);
    const sent = await drive([old.key, next.key], 1, async () => {
      await expect(
        client.tasks.changeSource(
          { channel: ch.key, address: 4, device: other.name },
          { deploy: true },
        ),
      ).rejects.toThrow(`channel ${text.name} holds string`);
      await client.tasks.executeCommand({ task: next.key, type: "start" });
    });
    // Commands arrive in order, so a stop would come before this start.
    expect(sent).toEqual([[next.key, "start"]]);
    expect(await ports(next.key)).toEqual(["AIN0", "AIN4"]);
  });

  describe("taking a channel from another task", () => {
    /** Creates a task that reads the first channel, and one that reads them all. */
    const createPair = async (
      channels: channel.Channel[],
    ): Promise<[old: task.Task, next: task.Task]> => {
      const old = await createRead((await createDevice()).key, channels);
      const next = await createRead((await createDevice()).key, [channels[0]]);
      return [old, next];
    };

    it("should find the channel, take it, and cache the other task", async () => {
      const [a, b] = await createChannels(2);
      const [old, next] = await createPair([a, b]);
      const check = async () =>
        (await client.arcs.retrieveAffectedPrograms({ tasks: [next.key] })).takes;
      expect(await check()).toEqual([
        {
          task: next.key,
          from: old.key,
          name: old.name,
          channels: [a.name],
          running: false,
          emptied: false,
          refusal: "",
        },
      ]);
      await client.tasks.provision(next.key, [], { takeFrom: [old.key] });
      expect(await ports(old.key)).toEqual(["AIN1"]);
      expect(await ports(next.key)).toEqual(["AIN0"]);
      expect(await check()).toEqual([]);
    });

    it("should leave the other task alone without the option", async () => {
      const [old, next] = await createPair(await createChannels(1));
      await client.tasks.provision(next.key);
      expect(await ports(old.key)).toEqual(["AIN0"]);
    });

    it("should restart a running task that keeps a channel", async () => {
      onTestFinished(await startRackHeartbeat(client, r));
      const [old, next] = await createPair(await createChannels(2));
      await setRunning(old.key, true);
      const sent = await drive(
        [old.key, next.key],
        1,
        async () => await client.tasks.provision(next.key, [], { takeFrom: [old.key] }),
      );
      expect(sent).toEqual([[old.key, "start"]]);
    });

    it("should stop a running task with no channels left", async () => {
      onTestFinished(await startRackHeartbeat(client, r));
      const [old, next] = await createPair(await createChannels(1));
      await setRunning(old.key, true);
      const sent = await drive(
        [old.key, next.key],
        1,
        async () => await client.tasks.provision(next.key, [], { takeFrom: [old.key] }),
      );
      expect(sent).toEqual([[old.key, "stop"]]);
    });

    it.each([1, 2])(
      "should name the %i tasks that fail to restart, after it tried them all",
      async (count) => {
        const [kept, ...taken] = await createChannels(count + 2);
        const [text] = await createChannels(1, DataType.STRING);
        const refused: task.Task[] = [];
        for (const ch of taken.slice(1))
          refused.push(await createRead((await createDevice()).key, [ch, text]));
        const fine = await createRead((await createDevice()).key, [taken[0], kept]);
        const next = await createRead((await createDevice()).key, taken.toReversed());
        const olds = [...refused, fine].map(({ key }) => key);
        onTestFinished(await startRackHeartbeat(client, r));
        for (const key of olds) await setRunning(key, true);
        const sent = await drive([...olds, next.key], 1, async () => {
          const error = await client.tasks
            .provision(next.key, [], { takeFrom: olds })
            .catch((e: unknown) => e);
          const { message } = errors.fromUnknown(error);
          for (const { name } of refused)
            expect(message).toMatch(
              new RegExp(
                `^Failed to restart ${name}: .*${text.name} holds string`,
                "m",
              ),
            );
        });
        expect(sent).toEqual([[fine.key, "start"]]);
        for (const key of olds) expect(await ports(key)).toEqual(["AIN1"]);
      },
    );
  });

  it("should fail for a channel that does not exist", async () => {
    await expect(
      client.tasks.changeSource({ channel: uniqueName("none"), address: 1 }),
    ).rejects.toSatisfy(NotFoundError.matches);
  });
});
