// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, type TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { NotFoundError } from "@/index";
import { createTestClient, newStoredChannel, secondsLinspace } from "@/testutil";

const client = createTestClient();

const seconds = (start: number, end: number): TimeRange =>
  TimeStamp.seconds(start).range(TimeStamp.seconds(end));

const readChunks = async (
  stream: ReadableStream<Uint8Array>,
): Promise<Uint8Array[]> => {
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  while (true) {
    const { done, value } = await reader.read();
    if (done) return chunks;
    chunks.push(value);
  }
};

const decode = (chunks: Uint8Array[]): string => {
  const decoder = new TextDecoder();
  return chunks.map((c) => decoder.decode(c, { stream: true })).join("");
};

const readText = async (stream: ReadableStream<Uint8Array>): Promise<string> =>
  decode(await readChunks(stream));

/** Creates a channel with a sample at each second, whose value is the second. */
const createSeconds = async (...at: number[]): Promise<channel.Channel> => {
  const ch = await newStoredChannel(client);
  await client.write(TimeStamp.seconds(at[0]), {
    time: at.map((s) => TimeStamp.seconds(s)),
    [ch.key]: at,
  });
  return ch;
};

describe("Reader", () => {
  describe("CSV", () => {
    it("should read channels by name, each with its own times", async () => {
      const a = await createSeconds(1, 3, 4);
      const b = await createSeconds(2, 4);
      const csv = await client.readCSV(seconds(0, 10), [a.name, b.name]);
      expect(await readText(csv)).toBe(
        `time,${a.name},${b.name}\n` +
          "1000000000,1,\n" +
          "2000000000,,2\n" +
          "3000000000,3,\n" +
          "4000000000,4,4\n",
      );
    });

    it.each<[string, TimeRange | TimeRange[], framer.ReadFileOptions, number[]]>([
      ["the samples inside the time range", seconds(2, 4), {}, [2, 3]],
      ["several time ranges", [seconds(6, 8), seconds(1, 3)], {}, [1, 2, 6, 7]],
      ["the newest rows", seconds(0, 10), { latest: 2 }, [7, 8]],
      ["the oldest rows", seconds(0, 10), { earliest: 1 }, [1]],
      [
        "every third sample",
        seconds(0, 10),
        { reduction: { variant: "stride", factor: 3 } },
        [1, 4, 7],
      ],
      ["only the header when there are no samples", seconds(20, 30), {}, []],
    ])("should read %s", async (_, tr, opts, expected) => {
      const { key, name } = await createSeconds(1, 2, 3, 4, 5, 6, 7, 8);
      expect(await readText(await client.readCSV(tr, [key], opts))).toBe(
        [`time,${name}`, ...expected.map((s) => `${s}000000000,${s}`), ""].join("\n"),
      );
    });

    it("should give each line of a body that comes in many chunks", async () => {
      const COUNT = 20_000;
      const STEP = 1_000;
      const dense = await newStoredChannel(client);
      await client.write(TimeStamp.seconds(1), {
        time: secondsLinspace(1, COUNT),
        [dense.key]: Array.from({ length: COUNT }, (_, i) => i + 1),
      });
      const sparse = await createSeconds(
        ...Array.from({ length: COUNT / STEP }, (_, i) => (i + 1) * STEP),
      );
      const csv = await client.readCSV(seconds(0, COUNT + 1), [dense.key, sparse.key]);
      const chunks = await readChunks(csv);
      expect(chunks.length).toBeGreaterThan(1);
      const lines = Array.from({ length: COUNT }, (_, i) => {
        const s = i + 1;
        return `${s}000000000,${s},${s % STEP === 0 ? s : ""}`;
      });
      expect(decode(chunks)).toBe(
        [`time,${dense.name},${sparse.name}`, ...lines, ""].join("\n"),
      );
    });
  });

  describe("TDMS", () => {
    it("should read the channels in the time group of a TDMS file", async () => {
      const { key, name } = await createSeconds(1, 2);
      const file = await readText(await client.readTDMS(seconds(0, 10), [key]));
      expect(file.startsWith("TDSm")).toBe(true);
      expect(file).toContain(`/'time'/'${name}'`);
    });
  });

  it.each(["readCSV", "readTDMS"] as const)(
    "should refuse a missing channel in %s",
    async (read) => {
      await expect(
        client[read]({ start: 0, end: 1 }, [`missing-${id.create()}`]),
      ).rejects.toThrow(NotFoundError);
    },
  );
});
