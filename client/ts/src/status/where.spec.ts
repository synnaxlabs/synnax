// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, id, TimeStamp } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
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
        const { key } = mustAt(statuses, Number(name) - 1);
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
    const held = keys();
    const first = mustAt(held, 0);
    const second = mustAt(held, 1);
    expect(compare.codePoints(first, second)).toBeGreaterThan(0);
  });
});

describe("live list in variant order", () => {
  const writer = createTestClient();

  /**
   * Creates a status for each name and variant, and opens a live list of them by
   * variant with a page of two.
   */
  const open = async (
    initial: Array<[name: string, variant: status.Variant]>,
    descending = false,
  ) => {
    const { key: label } = await writer.labels.create({
      name: id.create(),
      color: { type: "fixed", value: "#E774D0" },
    });
    const created = await writer.statuses.set(
      initial.map(([name, variant], i) => ({
        name,
        variant,
        message: "m",
        time: TimeStamp.seconds(i + 1),
        labels: [label],
      })),
    );
    const viewer = createTestClient();
    await viewer.connect();
    await waitForStreamLive(viewer.connection);
    const list = viewer.statuses.watch({
      where: { labels: [label] },
      order: { field: "variant", descending },
      limit: 2,
    });
    onTestFinished(list.onChange(() => {}));
    await list.retrieve();
    return {
      viewer,
      list,
      created,
      records: () => list.getCached()?.records ?? [],
      names: () => list.getCached()?.records.map(({ name }) => name),
      set: async (name: string, variant: status.Variant, time = TimeStamp.now()) => {
        const i = initial.findIndex(([n]) => n === name);
        expect(i).toBeGreaterThanOrEqual(0);
        const { key } = mustAt(created, i);
        await writer.statuses.set({ key, name, variant, message: "m", time });
      },
    };
  };

  const EVERY: Array<[string, status.Variant]> = [
    ["a", "disabled"],
    ["b", "success"],
    ["c", "info"],
    ["d", "loading"],
    ["e", "warning"],
    ["f", "error"],
  ];

  it.each([
    { descending: false, expected: ["f", "e", "d", "c", "b", "a"] },
    { descending: true, expected: ["a", "b", "c", "d", "e", "f"] },
  ])(
    "should page through every variant with descending $descending",
    async ({ descending, expected }) => {
      const { list, names } = await open(EVERY, descending);
      expect(names()).toEqual(expected.slice(0, 2));
      await list.more(2);
      expect(names()).toEqual(expected.slice(0, 4));
      await list.more(2);
      expect(names()).toEqual(expected);
    },
  );

  it("should order one variant by name, and names that tie across case by key", async () => {
    const { list, records, created } = await open([
      ["pump", "success"],
      ["Valve", "success"],
      ["Pump", "success"],
      ["motor", "success"],
    ]);
    await list.more(1);
    await list.more(1);
    const tied = [mustAt(created, 0).key, mustAt(created, 2).key].sort(
      compare.codePoints,
    );
    expect(records().map(({ key }) => key)).toEqual([
      mustAt(created, 3).key,
      ...tied,
      mustAt(created, 1).key,
    ]);
  });

  it("should move a status that takes a new variant", async () => {
    const { list, names, set } = await open(EVERY);
    // The list has not loaded status a yet.
    await set("a", "error");
    await expect.poll(names).toEqual(["a", "f", "e"]);
    await set("f", "success");
    await expect.poll(names).toEqual(["a", "e"]);
    await list.more(10);
    expect(names()).toEqual(["a", "e", "d", "c", "b", "f"]);
  });

  it("should hold a status once when its variant changes while its page loads", async () => {
    const { viewer, list, names, set } = await open(EVERY);
    const { responded, release } = holdResponses(viewer, "/status/retrieve");
    const loading = list.more(2);
    await responded;
    await set("d", "error");
    await expect.poll(names).toEqual(["d", "f", "e"]);
    release();
    await loading;
    expect(names()).toEqual(["d", "f", "e", "c"]);
  });

  it("should keep the place of a status that takes only a new time", async () => {
    const { list, records, names, set } = await open([
      ["Driver 1", "success"],
      ["Driver 2", "success"],
    ]);
    const orders: Array<string[] | undefined> = [];
    onTestFinished(list.onChange(() => orders.push(names())));
    const time = TimeStamp.seconds(100);
    await set("Driver 2", "success", time);
    await expect.poll(() => mustAt(records(), 1).time.valueOf()).toBe(time.valueOf());
    await set("Driver 1", "success", time);
    await expect.poll(() => mustAt(records(), 0).time.valueOf()).toBe(time.valueOf());
    expect(orders.length).toBeGreaterThan(0);
    for (const order of orders) expect(order).toEqual(["Driver 1", "Driver 2"]);
  });
});
