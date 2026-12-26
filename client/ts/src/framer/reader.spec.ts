// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeRange, id, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { NotFoundError, ValidationError } from "@/index";
import { createTestClient, newStoredChannel } from "@/testutil";

const client = createTestClient();

/** The nanoseconds of sample s: s seconds and s nanoseconds. */
const stamp = (s: number): number => s * 1_000_000_001;

/** The shortest time range that holds the samples from start to end. */
const timeRange = (start: number, end: number): CrudeTimeRange => ({
  start: stamp(start),
  end: stamp(end) + 1,
});

/** Creates a channel with the given samples, each of its own number. */
const createSamples = async (...samples: number[]): Promise<channel.Channel> => {
  const ch = await newStoredChannel(client);
  await client.write(stamp(samples[0]), {
    time: samples.map((s) => new TimeStamp(stamp(s))),
    [ch.key]: samples,
  });
  return ch;
};

describe("Reader", () => {
  describe("CSV", () => {
    it("should read channels by name in the order given, each with its own times", async () => {
      const a = await createSamples(0, 1, 3, 4);
      const b = await createSamples(2, 4);
      const csv = await client.readCSV(timeRange(0, 10), [b.name, a.name]);
      expect(await new Response(csv).text()).toBe(
        `time,${b.name},${a.name}\n` +
          "0,,0\n" +
          "1000000001,,1\n" +
          "2000000002,2,\n" +
          "3000000003,,3\n" +
          "4000000004,4,4\n",
      );
    });

    it.each<
      [string, CrudeTimeRange | CrudeTimeRange[], framer.ReadFileOptions, number[]]
    >([
      ["the samples inside the time range", timeRange(2, 4), {}, [2, 3, 4]],
      ["several time ranges", [timeRange(6, 7), timeRange(1, 2)], {}, [1, 2, 6, 7]],
      ["the newest rows", timeRange(0, 10), { latest: 2 }, [7, 8]],
      ["the oldest rows", timeRange(0, 10), { earliest: 1 }, [1]],
      [
        "every third sample",
        timeRange(0, 10),
        { reduction: { variant: "stride", factor: 3 } },
        [1, 4, 7],
      ],
      ["only the header when there are no samples", timeRange(20, 30), {}, []],
    ])("should read %s", async (_, tr, opts, expected) => {
      const { key, name } = await createSamples(1, 2, 3, 4, 5, 6, 7, 8);
      const csv = await client.readCSV(tr, [key], opts);
      expect(await new Response(csv).text()).toBe(
        [`time,${name}`, ...expected.map((s) => `${stamp(s)},${s}`), ""].join("\n"),
      );
    });

    it("should read many channels, each in its own column", async () => {
      const COUNT = 12;
      const channels = await Promise.all(
        Array.from({ length: COUNT }, (_, i) => createSamples(i)),
      );
      const csv = await client.readCSV(
        timeRange(0, COUNT),
        channels.map(({ key }) => key),
      );
      const lines = channels.map((_, i) =>
        [stamp(i), ...channels.map((_, j) => (i === j ? i : ""))].join(","),
      );
      expect(await new Response(csv).text()).toBe(
        [["time", ...channels.map(({ name }) => name)].join(","), ...lines, ""].join(
          "\n",
        ),
      );
    });

    it("should give each line of a body that comes in many chunks", async () => {
      const COUNT = 20_000;
      const STEP = 1_000;
      const dense = await createSamples(
        ...Array.from({ length: COUNT }, (_, i) => i + 1),
      );
      const sparse = await createSamples(
        ...Array.from({ length: COUNT / STEP }, (_, i) => (i + 1) * STEP),
      );
      const csv = await client.readCSV(timeRange(0, COUNT + 1), [
        dense.key,
        sparse.key,
      ]);
      const [body, copy] = csv.tee();
      const text = await new Response(body).text();
      const { value: firstChunk } = await copy.getReader().read();
      expect(firstChunk?.length).toBeLessThan(text.length);
      const lines = text.split("\n");
      const expected = [
        `time,${dense.name},${sparse.name}`,
        ...Array.from({ length: COUNT }, (_, i) => {
          const s = i + 1;
          return `${stamp(s)},${s},${s % STEP === 0 ? s : ""}`;
        }),
        "",
      ];
      expect(lines.length).toBe(expected.length);
      // Only the first wrong line, since a diff of the whole text takes minutes.
      const wrong = expected.findIndex((line, i) => line !== lines[i]);
      expect(lines[wrong]).toBe(expected[wrong]);
    });
  });

  describe("TDMS", () => {
    it("should read the channels in the time group of a TDMS file", async () => {
      const { key, name } = await createSamples(1, 2);
      const tdms = await client.readTDMS(timeRange(0, 10), [key]);
      const file = await new Response(tdms).text();
      expect(file.startsWith("TDSm")).toBe(true);
      expect(file).toContain(`/'time'/'${name}'`);
    });
  });

  describe.each(["readCSV", "readTDMS"] as const)("%s", (read) => {
    it("should refuse a missing channel", async () => {
      await expect(
        client[read](timeRange(0, 1), [`missing-${id.create()}`]),
      ).rejects.toThrow(NotFoundError);
    });

    it("should refuse time, which is not a channel", async () => {
      await expect(client[read](timeRange(0, 1), ["time"])).rejects.toThrow(
        ValidationError,
      );
    });
  });
});
