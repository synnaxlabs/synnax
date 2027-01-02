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
  type status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  countRequests,
  createRunningRack,
  createTestClient,
  createTestClientWithPolicy,
  RECONCILE_RETRY,
  type RequestCount,
} from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Problem } from "@/vis/problem";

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
  const host = await createRunningRack(client);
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

interface PartProps extends Partial<Problem.Report> {
  partKey: string;
}

const Part = ({ partKey, ...rest }: PartProps): null => {
  Problem.useReport(partKey, {
    name: partKey,
    stale: [],
    missing: [],
    unmatched: [],
    unreadable: [],
    deleted: [],
    ...rest,
  });
  return null;
};

const partsOf = (channels: channel.Channel[], count = channels.length) =>
  Array.from({ length: count }, (_, i) => ({
    partKey: `PT-${i}`,
    stale: [channels[i % channels.length].key],
  }));

interface RenderParams {
  parts: PartProps[];
  visible?: boolean;
  editable?: boolean;
}

/** Renders parts that report problems, and keeps each list of causes in order. */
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
  // The reports keep their identity, as those of a drawn part do.
  const View = ({ parts, visible = true, editable = false }: RenderParams) => (
    <Problem.Provider visible={visible} editable={editable}>
      {parts.map((part) => (
        <Part key={part.partKey} {...part} />
      ))}
      <Reader />
    </Problem.Provider>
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

/**
 * Renders another view and waits for its cause. It starts after the view of the spec,
 * which has then read each report that it can read.
 */
const awaitLaterCause = async (viewer?: Synnax): Promise<void> => {
  const parts = partsOf(await createChannels(1));
  const { causes } = await renderProblems({ parts }, viewer);
  await settled(() => expect(causes()).toHaveLength(1));
};

describe("Problem.Provider", () => {
  it("should name the failed task once for all its parts", async () => {
    const channels = await createChannels(3);
    const writer = await createWriter(channels);
    await fail(writer);
    const { causes } = await renderProblems({ parts: partsOf(channels) });
    await settled(() => expect(causes()).toHaveLength(1));
    expect(causes()[0]).toMatchObject({
      kind: "failed",
      source: writer.name,
      message: "Lost connection",
      opens: task.resourceID(writer.key),
    });
    expect(causes()[0].parts.map(({ name }) => name)).toEqual(["PT-0", "PT-1", "PT-2"]);
  });

  it("should follow the task while it fails, recovers, and fails again", async () => {
    const channels = await createChannels(1);
    const writer = await createWriter(channels);
    await fail(writer);
    const { causes } = await renderProblems({ parts: partsOf(channels) });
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
      expression: `return ${source.handle} * 2`,
    });
    const { causes } = await renderProblems({
      parts: [{ partKey: "PDT-1", stale: [calc.output] }],
    });
    await settled(() => expect(causes()[0]?.source).toEqual(writer.name));
    expect(causes()[0].parts[0].via).toContain(`is calculated from ${source.name}`);
  });

  it("should give the error of a failed calculation", async () => {
    const [source] = await createChannels(1);
    const calc = await client.calculations.create({
      name: id.create(),
      expression: `return ${source.handle} * 2`,
    });
    await client.channels.delete(source.key);
    const { causes } = await renderProblems({
      parts: [{ partKey: "PDT-1", stale: [calc.output] }],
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
    const { causes } = await renderProblems({ parts: partsOf(channels) }, denied);
    await settled(() => expect(causes()).toHaveLength(1));
    expect(causes()[0]).toMatchObject({ kind: "stale", message: "No new data" });
    expect(causes()[0].source).toBeUndefined();
  });

  it("should name the channel of a value that names no state", async () => {
    const [ch] = await createChannels(1);
    const { causes } = await renderProblems({
      parts: [{ partKey: "cell", name: "", unmatched: [ch.key] }],
    });
    await settled(() => expect(causes()[0]?.parts[0].name).toEqual(ch.name));
    expect(causes()).toHaveLength(1);
  });

  it("should blame the connection without asking the Core", async () => {
    const channels = await createChannels(1);
    const { causes } = await renderProblems(
      { parts: partsOf(channels) },
      client,
      connection.DEFAULT_STATUS,
    );
    await settled(() =>
      expect(causes()[0]).toMatchObject({ source: "Core", message: "Disconnected" }),
    );
  });

  it("should keep its causes while a new part is looked up", async () => {
    const [a, b] = await createChannels(2);
    const first = await createWriter([a]);
    const second = await createWriter([b]);
    await Promise.all([fail(first), fail(second)]);
    const parts = partsOf([a, b]);
    const { causes, seen, show } = await renderProblems({ parts: [parts[0]] });
    await settled(() => expect(causes()).toHaveLength(1));
    const { length } = seen;
    show({ parts });
    await settled(() => expect(causes()).toHaveLength(2));
    expect(seen.slice(length).every((c) => c.length > 0)).toBe(true);
    // The new part never shows with a guess before its task is known.
    expect(seen.flat().every(({ source }) => source != null)).toBe(true);
  });

  it("should show no cause while a person edits, and find them again after", async () => {
    const channels = await createChannels(1);
    await fail(await createWriter(channels));
    const parts = partsOf(channels);
    const { causes, show } = await renderProblems({ parts });
    await settled(() => expect(causes()).toHaveLength(1));
    show({ parts, editable: true });
    expect(causes()).toHaveLength(0);
    show({ parts });
    await settled(() => expect(causes()).toHaveLength(1));
  });

  it("should keep its causes while the view is hidden and shows again", async () => {
    const channels = await createChannels(1);
    await fail(await createWriter(channels));
    const parts = partsOf(channels);
    const { causes, seen, show } = await renderProblems({ parts });
    await settled(() => expect(causes()).toHaveLength(1));
    const { length } = seen;
    // A hidden view can drop its parts, and draws them again when it shows.
    show({ parts: [], visible: false });
    await awaitLaterCause();
    show({ parts });
    await awaitLaterCause();
    expect(seen.slice(length).every((c) => c.length === 1)).toBe(true);
  });

  describe("requests", { retry: RECONCILE_RETRY }, () => {
    const TARGETS = ["calculation", "channel", "task", "rack"].map(
      (name) => `/${name}/retrieve`,
    );
    const questionZ = z.object({
      where: z.record(
        z.string(),
        z.object({ in: z.array(z.union([z.string(), z.number()])) }),
      ),
    });

    /**
     * @returns the requests to each target, without those that name only other records.
     * The client reads each unknown record that another spec file renames.
     */
    const createAsked = (
      requests: RequestCount,
      channels: channel.Channel[],
      writer: task.Task,
    ) => {
      const own = new Set<unknown>([
        ...channels.map(({ key }) => key),
        writer.key,
        writer.rack,
      ]);
      return (target: string): unknown[] =>
        requests.to(target).filter((req) => {
          const { data } = questionZ.safeParse(req);
          if (data == null) return true;
          return Object.values(data.where).some((op) => op.in.some((k) => own.has(k)));
        });
    };

    it.each([1, 200])("should ask once for %i parts of one task", async (count) => {
      const channels = await createChannels(Math.min(count, 20));
      const writer = await createWriter(channels);
      await fail(writer);
      const viewer = createTestClient();
      await viewer.connect();
      const asked = createAsked(await countRequests(viewer), channels, writer);
      const { causes } = await renderProblems(
        { parts: partsOf(channels, count) },
        viewer,
      );
      await settled(() => expect(causes()[0]?.parts).toHaveLength(count));
      const counts = TARGETS.map((target) => asked(target).length);
      expect(Math.max(...counts)).toBeLessThanOrEqual(1);
      expect(asked("/task/retrieve")).toHaveLength(1);
    });

    it("should ask nothing new when a channel comes back and goes again", async () => {
      const channels = await createChannels(2);
      const writer = await createWriter(channels);
      await fail(writer);
      const viewer = createTestClient();
      const parts = partsOf(channels);
      const { causes, show } = await renderProblems({ parts }, viewer);
      await settled(() => expect(causes()[0]?.parts).toHaveLength(2));
      const asked = createAsked(await countRequests(viewer), channels, writer);
      show({ parts: [parts[0]] });
      await settled(() => expect(causes()[0]?.parts).toHaveLength(1));
      show({ parts });
      await settled(() => expect(causes()[0]?.parts).toHaveLength(2));
      expect(TARGETS.flatMap(asked)).toEqual([]);
    });

    it("should ask nothing while the view is hidden", async () => {
      const channels = await createChannels(1);
      const writer = await createWriter(channels);
      await fail(writer);
      const viewer = createTestClient();
      await viewer.connect();
      const asked = createAsked(await countRequests(viewer), channels, writer);
      const parts = partsOf(channels);
      const { causes, show } = await renderProblems({ parts, visible: false }, viewer);
      await awaitLaterCause(viewer);
      expect(causes()).toEqual([]);
      expect(TARGETS.flatMap(asked)).toEqual([]);
      show({ parts });
      await settled(() => expect(causes()).toHaveLength(1));
    });
  });
});
