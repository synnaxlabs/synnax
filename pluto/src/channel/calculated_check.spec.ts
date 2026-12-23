// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, group, Synnax as Client } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createOldChannels,
  createTestClient,
  newCalculatedChannel,
  newIndexedPair,
  newVirtualChannel,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { DataType, id } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const root = createTestClient();

type Where = NonNullable<Channel.ListQuery["where"]>;

const live = async (client: Client) => {
  await waitForStreamLive(client.connection);
  return await createAsyncSynnaxWrapper({ client });
};

// A folder for one test, so that a list of it holds every channel that matches. A
// calculation names its input by the path from the top level, as the input is in the
// folder.
interface Folder {
  key: group.Key;
  virtual: () => Promise<channel.Channel>;
  stored: () => Promise<channel.Channel>;
  calculated: () => Promise<channel.Channel>;
}

const newFolder = async (): Promise<Folder> => {
  const { key, name: folderName } = await createChannelGroup(root);
  const virtual = async () =>
    await root.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      virtual: true,
      group: key,
    });
  const stored = async () => {
    const [index] = await createOldChannels(root, [
      {
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
        group: key,
      },
    ]);
    return await root.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      index: index.key,
      group: key,
    });
  };
  const calculated = async () => {
    const src = await virtual();
    const { output } = await root.calculations.create({
      name: id.create(),
      expression: `return ${folderName}.${src.name} * 2`,
      group: key,
    });
    return await root.channels.retrieve(output);
  };
  return { key, virtual, stored, calculated };
};

const renderList = async (folder: Folder, where: Where) => {
  const wrapper = await live(createTestClient());
  const { result } = renderHook(
    () =>
      Channel.useList({
        query: { where: { and: [{ groups: [folder.key] }, where] } },
        eager: true,
      }),
    { wrapper },
  );
  await waitFor(() => expect(result.current.answered).toBe(true));
  return result;
};

// Creates a channel that the list matches after the changes before it, and waits until
// the list holds it, so the list has taken every change made before it.
const settle = async (
  result: Awaited<ReturnType<typeof renderList>>,
  create: () => Promise<channel.Channel>,
) => {
  const marker = await create();
  await waitFor(() => expect(result.current.data).toContain(marker.key));
};

describe("Check: the calculated channel line", () => {
  describe("Core retrieve", () => {
    const named: Record<string, channel.Channel> = {};
    beforeAll(async () => {
      named.src = await newVirtualChannel(root);
      named.plain = await newVirtualChannel(root);
      [named.index, named.stored] = await newIndexedPair(root);
      named.output = await newCalculatedChannel(root, `return ${named.src.name} * 2`);
    });

    it.each<[string, Where, string[]]>([
      ["calculated", { calculated: true }, ["output"]],
      ["not calculated", { calculated: false }, ["src", "plain", "index", "stored"]],
      ["virtual", { virtual: true }, ["src", "plain", "output"]],
      ["not virtual", { virtual: false }, ["index", "stored"]],
      ["virtual and calculated", { virtual: true, calculated: true }, ["output"]],
      ["not virtual and calculated", { virtual: false, calculated: true }, []],
      ["stored", { virtual: false, calculated: false }, ["index", "stored"]],
      [
        "the CSV picker line",
        { or: [{ virtual: false }, { calculated: true }] },
        ["index", "stored", "output"],
      ],
      [
        "not calculated, by not",
        { not: { calculated: true } },
        ["src", "plain", "index", "stored"],
      ],
    ])("should match %s", async (_, where, expected) => {
      const keys = Object.values(named).map((c) => c.key);
      const found = await root.channels.retrieve({
        where: { and: [{ key: { in: keys } }, where] },
      });
      const names = Object.entries(named)
        .filter(([, c]) => found.some((f) => f.key === c.key))
        .map(([n]) => n);
      expect(names.sort()).toEqual([...expected].sort());
    });
  });

  describe("live lists", () => {
    it("should keep a new calculation's output out of a list of other channels", async () => {
      const folder = await newFolder();
      const result = await renderList(folder, { calculated: false });
      const output = await folder.calculated();
      await settle(result, folder.virtual);
      expect(result.current.data).not.toContain(output.key);
    });

    it("should keep a new calculation's output out of the stored channel list", async () => {
      const folder = await newFolder();
      const result = await renderList(folder, { virtual: false, calculated: false });
      const output = await folder.calculated();
      await settle(result, folder.stored);
      expect(result.current.data).not.toContain(output.key);
    });

    it("should keep a new calculation's output out of a list of channels that are not virtual", async () => {
      const folder = await newFolder();
      const result = await renderList(folder, { virtual: false });
      const output = await folder.calculated();
      await settle(result, folder.stored);
      expect(result.current.data).not.toContain(output.key);
    });

    it.each<[string, Where]>([
      ["calculated", { calculated: true }],
      ["the CSV picker line", { or: [{ virtual: false }, { calculated: true }] }],
      ["virtual", { virtual: true }],
    ])(
      "should add a new calculation's output to a list of %s channels",
      async (_, where) => {
        const folder = await newFolder();
        const result = await renderList(folder, where);
        const output = await folder.calculated();
        await waitFor(() => expect(result.current.data).toContain(output.key));
      },
    );

    it("should keep a renamed output in a list of calculated channels", async () => {
      const folder = await newFolder();
      const output = await folder.calculated();
      const result = await renderList(folder, { calculated: true });
      await waitFor(() => expect(result.current.data).toContain(output.key));
      const name = `renamed_${id.create()}`;
      await root.channels.rename(output.key, name);
      await settle(result, folder.calculated);
      expect(result.current.data).toContain(output.key);
      expect(result.current.getItem(output.key)?.name).toEqual(name);
    });

    it("should drop a deleted calculation's output from a list of calculated channels", async () => {
      const folder = await newFolder();
      const output = await folder.calculated();
      const result = await renderList(folder, { calculated: true });
      await waitFor(() => expect(result.current.data).toContain(output.key));
      await root.calculations.delete(output.payload.calculation!);
      await settle(result, folder.calculated);
      expect(result.current.data).not.toContain(output.key);
      const left = await root.channels.retrieve({
        where: { and: [{ key: { in: [output.key] } }, { calculated: true }] },
      });
      expect(left).toEqual([]);
    });
  });
});
