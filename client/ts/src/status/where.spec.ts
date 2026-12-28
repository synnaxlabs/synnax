// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, id, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { status } from "@/status";
import { createTestClient, holdResponses, waitForStreamLive } from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("Where", () => {
  vectors.itFiltersLive(
    vectors.read("statuses", status.statusZ(), status.whereZ),
    () => {
      const client = createTestClient();
      const run = id.create();
      let labels = new Map<string, string>();
      const keyOf = (key: string): string => `${key}-${run}`;
      return {
        client,
        target: "/status/retrieve",
        prepare: async (records) => {
          labels = await vectors.createLabels(
            client,
            records.flatMap(([, s]) => s.labels ?? []),
          );
          return {
            keys: new Map(records.map(([alias, s]) => [alias, keyOf(s.key)])),
            values: new Map<unknown, unknown>([
              ...labels,
              ...records.map(([, s]): [string, string] => [s.key, keyOf(s.key)]),
            ]),
          };
        },
        write: async (records) => {
          await client.statuses.set(
            records.map(([, s]) => ({
              ...s,
              key: keyOf(s.key),
              labels: s.labels?.map((l) => labels.get(l) ?? l),
            })),
          );
        },
        watch: (where) => client.statuses.watch({ where }),
      };
    },
  );
});

describe("live list in time order", () => {
  const writer = createTestClient();

  /**
   * Creates statuses "1" to "6", each with its name in seconds as its time, and opens a
   * live list of them with a page of two.
   */
  const open = async (descending: boolean) => {
    const { key: label } = await writer.labels.create({
      name: id.create(),
      color: { type: "fixed", value: "#E774D0" },
    });
    const statuses = await writer.statuses.set(
      [1, 2, 3, 4, 5, 6].map((n) => ({
        name: `${n}`,
        variant: "info" as const,
        message: "m",
        time: TimeStamp.seconds(n),
        labels: [label],
      })),
    );
    const viewer = createTestClient();
    await viewer.connect();
    await waitForStreamLive(viewer.connection);
    const list = viewer.statuses.watch({
      where: { labels: [label] },
      order: { field: "time", descending },
      limit: 2,
    });
    onTestFinished(list.onChange(() => {}));
    await list.retrieve();
    return {
      viewer,
      list,
      names: () => list.getCached()?.records.map(({ name }) => name),
      setTime: async (name: string, seconds: number) => {
        const { key } = statuses[Number(name) - 1];
        await writer.statuses.set({
          key,
          name,
          variant: "info",
          message: "m",
          time: TimeStamp.seconds(seconds),
        });
      },
    };
  };

  it("should move a status that takes a new time to the top, newest first", async () => {
    const { list, names, setTime } = await open(true);
    expect(names()).toEqual(["6", "5"]);
    await setTime("5", 10);
    await expect.poll(names).toEqual(["5", "6"]);
    // The list has not loaded status 1 yet.
    await setTime("1", 11);
    await expect.poll(names).toEqual(["1", "5", "6"]);
    await list.more(2);
    expect(names()).toEqual(["1", "5", "6", "4", "3"]);
    await list.more(2);
    expect(names()).toEqual(["1", "5", "6", "4", "3", "2"]);
  });

  it("should move a status that takes a new time to the end, oldest first", async () => {
    const { list, names, setTime } = await open(false);
    expect(names()).toEqual(["1", "2"]);
    await setTime("1", 10);
    await expect.poll(names).toEqual(["2", "3"]);
    await list.more(10);
    expect(names()).toEqual(["2", "3", "4", "5", "6", "1"]);
  });

  it("should hold a status once when it moves while its page loads", async () => {
    const { viewer, list, names, setTime } = await open(true);
    const { responded, release } = holdResponses(viewer, "/status/retrieve");
    const loading = list.more(2);
    await responded;
    await setTime("4", 10);
    await expect.poll(names).toEqual(["4", "6", "5"]);
    release();
    await loading;
    expect(names()).toEqual(["4", "6", "5", "3"]);
  });

  it("should break a tie by key", async () => {
    const { list, setTime } = await open(true);
    await setTime("1", 6);
    const keys = () => list.getCached()?.records.map(({ key }) => key) ?? [];
    await expect.poll(keys).toHaveLength(3);
    const [first, second] = keys();
    expect(compare.codePoints(first, second)).toBeGreaterThan(0);
  });
});
