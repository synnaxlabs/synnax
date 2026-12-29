// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  connection,
  DataType,
  rack,
  type status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  countRequests,
  createTestClient,
  createTestClientWithPolicy,
  RECONCILE_RETRY,
} from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Problem } from "@/schematic/problem";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const createChannels = async (count: number): Promise<channel.Channel[]> =>
  await client.channels.create(
    Array.from({ length: count }, () => ({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );

/** @returns a task that writes the channels, on a rack whose Driver runs. */
const createWriter = async (channels: channel.Channel[]): Promise<task.Task> => {
  const host = await client.racks.create({ name: id.create() });
  await client.statuses.set<typeof rack.statusDetailsZ>({
    owner: rack.resourceID(host.key),
    name: host.name,
    variant: "success",
    message: "Driver running",
    details: { running: true },
  });
  return await host.createTask({
    name: `Sensors ${id.create()}`,
    type: "labjack_read",
    config: {
      channels: channels.map(({ key }, i) => ({
        type: "analog",
        key: String(i),
        channel: key,
        port: `AIN${i}`,
      })),
    },
  });
};

const setStatus = async (
  { key, name }: Pick<task.Task, "key" | "name">,
  running: boolean,
  crude: Pick<status.Crude, "variant" | "message" | "description">,
): Promise<void> => {
  await client.statuses.set<task.StatusDetailsZodObject>({
    ...crude,
    owner: task.resourceID(key),
    name,
    details: { running, cmd: "", configHash: "" },
  });
};

const fail = async (writer: task.Task, message = "Lost connection"): Promise<void> =>
  await setStatus(writer, false, { variant: "error", message });

interface SymbolProps extends Partial<Node.Indicator.Report> {
  nodeKey: string;
}

const Symbol = ({ nodeKey, ...rest }: SymbolProps): null => {
  Node.Indicator.useReport(nodeKey, {
    name: nodeKey,
    stale: [],
    missing: [],
    unmatched: [],
    unreadable: [],
    deleted: false,
    ...rest,
  });
  return null;
};

const symbolsOf = (channels: channel.Channel[], count = channels.length) =>
  Array.from({ length: count }, (_, i) => ({
    nodeKey: `PT-${i}`,
    stale: [channels[i % channels.length].key],
  }));

interface RenderParams {
  symbols: SymbolProps[];
  visible?: boolean;
  editable?: boolean;
}

/** Renders symbols that report problems, and keeps each list of causes in order. */
const renderProblems = async (
  initial: RenderParams,
  viewer: Synnax = client,
  connectionStatus: connection.Status = CONNECTED,
) => {
  const seen: Problem.Cause[][] = [];
  const Reader = (): null => {
    seen.push(Problem.useCauses());
    return null;
  };
  // The reports keep their identity, as those of a drawn symbol do.
  const View = ({ symbols, visible = true, editable = false }: RenderParams) => (
    <Node.Indicator.Provider visible={visible}>
      <Problem.Provider visible={visible} editable={editable}>
        {symbols.map((symbol) => (
          <Symbol key={symbol.nodeKey} {...symbol} />
        ))}
        <Reader />
      </Problem.Provider>
    </Node.Indicator.Provider>
  );
  const Wrapper: FC<PropsWithChildren> = await createAsyncSynnaxWrapper({
    client: viewer,
    connectionStatus,
  });
  const { rerender } = render(<View {...initial} />, { wrapper: Wrapper });
  return {
    seen,
    causes: (): Problem.Cause[] => seen[seen.length - 1],
    show: (params: RenderParams): void => rerender(<View {...params} />),
  };
};

const settled = async (assert: () => void): Promise<void> =>
  await waitFor(assert, { timeout: 5000 });

describe("Problem.Provider", () => {
  it("should name the failed task once for all its symbols", async () => {
    const channels = await createChannels(3);
    const writer = await createWriter(channels);
    await fail(writer);
    const { causes } = await renderProblems({ symbols: symbolsOf(channels) });
    await settled(() => expect(causes()).toHaveLength(1));
    expect(causes()[0]).toMatchObject({
      kind: "failed",
      source: writer.name,
      message: "Lost connection",
      opens: task.resourceID(writer.key),
    });
    expect(causes()[0].symbols.map(({ name }) => name)).toEqual([
      "PT-0",
      "PT-1",
      "PT-2",
    ]);
  });

  it("should follow the task while it fails, recovers, and fails again", async () => {
    const channels = await createChannels(1);
    const writer = await createWriter(channels);
    await fail(writer);
    const { causes } = await renderProblems({ symbols: symbolsOf(channels) });
    await settled(() => expect(causes()[0]?.message).toEqual("Lost connection"));
    await act(async () => {
      await setStatus(writer, true, { variant: "success", message: "Task running" });
    });
    await settled(() => expect(causes()[0]?.message).toEqual("No new data"));
    expect(causes()[0].source).toEqual(writer.name);
    await act(async () => await fail(writer, "Lost power"));
    await settled(() => expect(causes()[0]?.message).toEqual("Lost power"));
  });

  it("should trace a calculated channel to the task of its input", async () => {
    const [source] = await createChannels(1);
    const writer = await createWriter([source]);
    await fail(writer);
    const calc = await client.calculations.create({
      name: id.create(),
      expression: `return ${source.name} * 2`,
    });
    const { causes } = await renderProblems({
      symbols: [{ nodeKey: "PDT-1", stale: [calc.output] }],
    });
    await settled(() => expect(causes()[0]?.source).toEqual(writer.name));
    expect(causes()[0].symbols[0].via).toContain(`is calculated from ${source.name}`);
  });

  it("should give the error of a failed calculation", async () => {
    const [source] = await createChannels(1);
    const calc = await client.calculations.create({
      name: id.create(),
      expression: `return ${source.name} * 2`,
    });
    await client.channels.delete(source.key);
    const { causes } = await renderProblems({
      symbols: [{ nodeKey: "PDT-1", stale: [calc.output] }],
    });
    await settled(() =>
      expect(causes()[0]).toMatchObject({
        kind: "failed",
        message: "Failed to compile calculation",
      }),
    );
  });

  it("should give no reason to a user who cannot read the task", async () => {
    const channels = await createChannels(1);
    await fail(await createWriter(channels));
    const denied = await createTestClientWithPolicy(client, []);
    const { causes } = await renderProblems({ symbols: symbolsOf(channels) }, denied);
    await settled(() => expect(causes()).toHaveLength(1));
    expect(causes()[0]).toMatchObject({ kind: "stale", message: "No new data" });
    expect(causes()[0].source).toBeUndefined();
  });

  it("should blame the connection without asking the Core", async () => {
    const channels = await createChannels(1);
    const { causes } = await renderProblems(
      { symbols: symbolsOf(channels) },
      client,
      connection.DEFAULT_STATUS,
    );
    await settled(() =>
      expect(causes()[0]).toMatchObject({ source: "Core", message: "Disconnected" }),
    );
  });

  it("should keep its causes while a new symbol is looked up", async () => {
    const [a, b] = await createChannels(2);
    const first = await createWriter([a]);
    const second = await createWriter([b]);
    await Promise.all([fail(first), fail(second)]);
    const symbols = symbolsOf([a, b]);
    const { causes, seen, show } = await renderProblems({ symbols: [symbols[0]] });
    await settled(() => expect(causes()).toHaveLength(1));
    const { length } = seen;
    show({ symbols });
    await settled(() => expect(causes()).toHaveLength(2));
    expect(seen.slice(length).every((c) => c.length > 0)).toBe(true);
    // The new symbol never shows with a guess before its task is known.
    expect(seen.flat().every(({ source }) => source != null)).toBe(true);
  });

  it("should show no cause while a person edits, and find them again after", async () => {
    const channels = await createChannels(1);
    await fail(await createWriter(channels));
    const symbols = symbolsOf(channels);
    const { causes, show } = await renderProblems({ symbols });
    await settled(() => expect(causes()).toHaveLength(1));
    show({ symbols, editable: true });
    expect(causes()).toHaveLength(0);
    show({ symbols });
    await settled(() => expect(causes()).toHaveLength(1));
  });

  it("should keep its causes while the schematic is hidden and shows again", async () => {
    const channels = await createChannels(1);
    await fail(await createWriter(channels));
    const symbols = symbolsOf(channels);
    const { causes, seen, show } = await renderProblems({ symbols });
    await settled(() => expect(causes()).toHaveLength(1));
    const { length } = seen;
    // A hidden schematic drops its symbols, and draws them again when it shows.
    show({ symbols: [], visible: false });
    await act(async () => await new Promise((resolve) => setTimeout(resolve, 500)));
    show({ symbols });
    await act(async () => await new Promise((resolve) => setTimeout(resolve, 1500)));
    expect(seen.slice(length).every((c) => c.length === 1)).toBe(true);
  });

  describe("requests", { retry: RECONCILE_RETRY }, () => {
    const TARGETS = ["calculation", "channel", "task", "rack"].map(
      (name) => `/${name}/retrieve`,
    );

    it.each([1, 200])("should ask once for %i symbols of one task", async (count) => {
      const channels = await createChannels(Math.min(count, 20));
      await fail(await createWriter(channels));
      const viewer = createTestClient();
      await viewer.connect();
      const requests = await countRequests(viewer);
      const { causes } = await renderProblems(
        { symbols: symbolsOf(channels, count) },
        viewer,
      );
      await settled(() => expect(causes()[0]?.symbols).toHaveLength(count));
      const counts = TARGETS.map((target) => requests.to(target).length);
      expect(Math.max(...counts)).toBeLessThanOrEqual(1);
      expect(requests.to("/task/retrieve")).toHaveLength(1);
    });

    it("should ask nothing new when a channel comes back and goes again", async () => {
      const channels = await createChannels(2);
      await fail(await createWriter(channels));
      const viewer = createTestClient();
      const symbols = symbolsOf(channels);
      const { causes, show } = await renderProblems({ symbols }, viewer);
      await settled(() => expect(causes()[0]?.symbols).toHaveLength(2));
      const requests = await countRequests(viewer);
      show({ symbols: [symbols[0]] });
      await settled(() => expect(causes()[0]?.symbols).toHaveLength(1));
      show({ symbols });
      await settled(() => expect(causes()[0]?.symbols).toHaveLength(2));
      expect(TARGETS.flatMap((target) => requests.to(target))).toEqual([]);
    });

    it("should ask nothing while the schematic is hidden", async () => {
      const channels = await createChannels(1);
      await fail(await createWriter(channels));
      const viewer = createTestClient();
      await viewer.connect();
      const requests = await countRequests(viewer);
      const symbols = symbolsOf(channels);
      const { causes, show } = await renderProblems(
        { symbols, visible: false },
        viewer,
      );
      await act(async () => await new Promise((resolve) => setTimeout(resolve, 1500)));
      expect(causes()).toEqual([]);
      expect(TARGETS.flatMap((target) => requests.to(target))).toEqual([]);
      show({ symbols });
      await settled(() => expect(causes()).toHaveLength(1));
    });
  });
});
