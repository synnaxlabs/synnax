// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeSeries,
  DataType,
  id,
  math,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { NotFoundError } from "@/index";
import { createTestClient, newStoredChannel, secondsLinspace } from "@/testutil";

const client = createTestClient();

const delimiter = "\n";

const streamToString = async (stream: ReadableStream<Uint8Array>): Promise<string> => {
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    chunks.push(value);
  }
  const decoder = new TextDecoder();
  return chunks.map((c) => decoder.decode(c)).join("");
};

const parseCSV = (csv: string): string[][] => {
  const lines = csv.trim().split(delimiter);
  return lines.map((line) => line.split(","));
};

const streamToRecords = async (
  stream: ReadableStream<Uint8Array>,
): Promise<string[][]> => {
  const csv = await streamToString(stream);
  return parseCSV(csv);
};

describe("Reader", () => {
  describe("CSV", () => {
    it("should export channels written with one time", async () => {
      const data1 = await newStoredChannel(client);
      const data2 = await newStoredChannel(client);
      const start = TimeStamp.seconds(1);
      const writer = await client.openWriter({
        start,
        channels: [data1.key, data2.key],
      });
      await writer.write({
        time: [TimeStamp.seconds(1), TimeStamp.seconds(2), TimeStamp.seconds(3)],
        [data1.key]: [10, 20, 30],
        [data2.key]: [100, 200, 300],
      });
      await writer.commit();
      await writer.close();
      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) },
        [data1.key, data2.key],
      );
      const records = await streamToRecords(stream);
      expect(records).toEqual([
        ["time", data1.name, data2.name],
        ["1000000000", "10", "100"],
        ["2000000000", "20", "200"],
        ["3000000000", "30", "300"],
      ]);
    });
    it("should export only the newest and oldest rows", async () => {
      const data = await newStoredChannel(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data.key],
      });
      await writer.write({
        time: [TimeStamp.seconds(1), TimeStamp.seconds(2), TimeStamp.seconds(3)],
        [data.key]: [10, 20, 30],
      });
      await writer.commit();
      await writer.close();
      const tr = { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) };
      const keys = [data.key];
      expect(
        await streamToRecords(await client.readCSV(tr, keys, { latest: 2 })),
      ).toEqual([
        ["time", data.name],
        ["2000000000", "20"],
        ["3000000000", "30"],
      ]);
      expect(
        await streamToRecords(await client.readCSV(tr, keys, { earliest: 1 })),
      ).toEqual([
        ["time", data.name],
        ["1000000000", "10"],
      ]);
    });
    it("should export one header and the rows of several time ranges", async () => {
      const data = await newStoredChannel(client);
      await client.write(TimeStamp.seconds(1), {
        time: secondsLinspace(1, 8),
        [data.key]: [1, 2, 3, 4, 5, 6, 7, 8],
      });
      const stream = await client.readCSV(
        [
          { start: TimeStamp.seconds(6), end: TimeStamp.seconds(8) },
          { start: TimeStamp.seconds(1), end: TimeStamp.seconds(3) },
        ],
        [data.key],
      );
      expect(await streamToRecords(stream)).toEqual([
        ["time", data.name],
        ["1000000000", "1"],
        ["2000000000", "2"],
        ["6000000000", "6"],
        ["7000000000", "7"],
      ]);
    });
    it("should export multiple channels with different times", async () => {
      const data1 = await newStoredChannel(client);
      const data2 = await newStoredChannel(client);
      const writer1 = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data1.key],
      });
      await writer1.write({
        time: [TimeStamp.seconds(1), TimeStamp.seconds(3), TimeStamp.seconds(5)],
        [data1.key]: [100, 300, 500],
      });
      await writer1.commit();
      await writer1.close();

      const writer2 = await client.openWriter({
        start: TimeStamp.seconds(2),
        channels: [data2.key],
      });
      await writer2.write({
        time: [TimeStamp.seconds(2), TimeStamp.seconds(4), TimeStamp.seconds(6)],
        [data2.key]: [200, 400, 600],
      });
      await writer2.commit();
      await writer2.close();
      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) },
        [data1.key, data2.key],
      );
      const records = await streamToRecords(stream);
      expect(records).toEqual([
        ["time", data1.name, data2.name],
        ["1000000000", "100", ""],
        ["2000000000", "", "200"],
        ["3000000000", "300", ""],
        ["4000000000", "", "400"],
        ["5000000000", "500", ""],
        ["6000000000", "", "600"],
      ]);
    });
    it("should allow downsampling", async () => {
      const data = await newStoredChannel(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data.key],
      });
      await writer.write({
        time: [
          TimeStamp.seconds(1),
          TimeStamp.seconds(2),
          TimeStamp.seconds(3),
          TimeStamp.seconds(4),
          TimeStamp.seconds(5),
        ],
        [data.key]: [10, 20, 30, 40, 50],
      });
      await writer.commit();
      await writer.close();
      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) },
        [data.key],
        { reduction: { variant: "stride", factor: 2 } },
      );
      const records = await streamToRecords(stream);
      expect(records).toEqual([
        ["time", data.name],
        ["1000000000", "10"],
        ["3000000000", "30"],
        ["5000000000", "50"],
      ]);
    });
    it("should handle channels at different uneven rates with correct row ordering", async () => {
      const dataFast = await newStoredChannel(client);
      const dataSlow = await newStoredChannel(client);
      const baseTime = TimeStamp.nanoseconds(0);
      const writerFast = await client.openWriter({
        start: baseTime,
        channels: [dataFast.key],
      });
      await writerFast.write({
        time: [
          TimeStamp.nanoseconds(0),
          TimeStamp.nanoseconds(1),
          TimeStamp.nanoseconds(2),
          TimeStamp.nanoseconds(3),
          TimeStamp.nanoseconds(4),
          TimeStamp.nanoseconds(5),
        ],
        [dataFast.key]: [1.0, 1.1, 1.2, 1.3, 1.4, 1.5],
      });
      await writerFast.commit();
      await writerFast.close();

      const writerSlow = await client.openWriter({
        start: baseTime,
        channels: [dataSlow.key],
      });
      await writerSlow.write({
        time: [TimeStamp.nanoseconds(0), TimeStamp.nanoseconds(5)],
        [dataSlow.key]: [2.0, 2.5],
      });
      await writerSlow.commit();
      await writerSlow.close();

      const stream = await client.readCSV(
        {
          start: baseTime,
          end: TimeStamp.nanoseconds(6),
        },
        [dataFast.key, dataSlow.key],
      );
      const records = await streamToRecords(stream);
      expect(records).toEqual([
        ["time", dataFast.name, dataSlow.name],
        ["0", "1", "2"],
        ["1", "1.1", ""],
        ["2", "1.2", ""],
        ["3", "1.3", ""],
        ["4", "1.4", ""],
        ["5", "1.5", "2.5"],
      ]);
    });
    it("should handle large amounts of channels", async () => {
      const numGroups = 5;
      const channelsPerGroup = 3;
      const dataKeys: channel.Key[] = [];
      const expectedColumns = 1 + numGroups * channelsPerGroup;

      // Store timestamps written per group for building expected rows later
      interface GroupWrite {
        groupIdx: number;
        timestamps: bigint[];
        values: number[][]; // values[sampleIdx][channelIdx]
      }
      const groupWrites: GroupWrite[] = [];

      for (let g = 0; g < numGroups; g++) {
        const groupChannels: channel.Key[] = [];
        for (let c = 0; c < channelsPerGroup; c++) {
          const data = await newStoredChannel(client);
          dataKeys.push(data.key);
          groupChannels.push(data.key);
        }
        const writer = await client.openWriter({
          start: TimeStamp.seconds(g + 1),
          channels: groupChannels,
        });
        const ts1 = TimeStamp.seconds(g + 1);
        const ts2 = TimeStamp.seconds(g + 2);
        const writeData: Record<channel.Key | "time", CrudeSeries> = {
          time: [ts1, ts2],
        };
        for (let c = 0; c < channelsPerGroup; c++)
          writeData[groupChannels[c]] = [g * 10 + c, g * 10 + c + 1];

        await writer.write(writeData);
        await writer.commit();
        await writer.close();

        groupWrites.push({
          groupIdx: g,
          timestamps: [ts1.valueOf(), ts2.valueOf()],
          values: [
            Array.from({ length: channelsPerGroup }, (_, c) => g * 10 + c),
            Array.from({ length: channelsPerGroup }, (_, c) => g * 10 + c + 1),
          ],
        });
      }

      const rowsByTime = new Map<string, string[]>();
      for (const gw of groupWrites)
        for (let i = 0; i < gw.timestamps.length; i++) {
          const timeStr = gw.timestamps[i].toString();
          if (!rowsByTime.has(timeStr))
            rowsByTime.set(timeStr, Array(expectedColumns).fill(""));

          const row = rowsByTime.get(timeStr)!;
          const colOffset = 1 + gw.groupIdx * channelsPerGroup;
          row[0] = timeStr;
          for (let c = 0; c < channelsPerGroup; c++)
            row[colOffset + c] = gw.values[i][c].toString();
        }

      const sortedTimes = Array.from(rowsByTime.keys())
        .map((k) => BigInt(k))
        .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
        .map((k) => k.toString());

      const expectedRows: string[][] = [];
      for (const timeStr of sortedTimes) expectedRows.push(rowsByTime.get(timeStr)!);

      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(20) },
        dataKeys,
      );
      const rows = await streamToRecords(stream);
      expect(rows.length).toBeGreaterThan(1);
      expect(rows.slice(1)).toEqual(expectedRows);
      rows.forEach((row) => {
        expect(row).toHaveLength(expectedColumns);
      });
    });

    it("should handle empty data gracefully", async () => {
      const data = await newStoredChannel(client);
      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) },
        [data.key],
      );
      const rows = await streamToRecords(stream);
      expect(rows).toEqual([["time", data.name]]);
    });

    it("should export a channel with its time, under its name", async () => {
      const data = await client.channels.create({
        name: `my_sensor_data_${id.create()}`,
        dataType: DataType.FLOAT64,
      });
      await client.write(TimeStamp.nanoseconds(1), {
        time: [TimeStamp.nanoseconds(1)],
        [data.key]: [42],
      });
      const stream = await client.readCSV(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(100000) },
        [data.key],
      );
      const records = await streamToRecords(stream);
      expect(records).toEqual([
        ["time", data.name],
        ["1", "42"],
      ]);
    });
    it("should handle channels across domains with gaps in them", async () => {
      const data = await newStoredChannel(client);
      let writer = await client.openWriter({
        start: TimeStamp.nanoseconds(101),
        channels: [data.key],
      });
      await writer.write({
        time: [
          TimeStamp.nanoseconds(101),
          TimeStamp.nanoseconds(102),
          TimeStamp.nanoseconds(103),
        ],
        [data.key]: [10, 11, 12],
      });
      await writer.commit();
      await writer.close();
      writer = await client.openWriter({
        start: TimeStamp.nanoseconds(1),
        channels: [data.key],
      });
      await writer.write({
        time: [
          TimeStamp.nanoseconds(1),
          TimeStamp.nanoseconds(2),
          TimeStamp.nanoseconds(3),
        ],
        [data.key]: [1, 2, 3],
      });
      await writer.commit();
      await writer.close();
      const stream = await client.readCSV(
        { start: TimeStamp.nanoseconds(3), end: TimeStamp.nanoseconds(103) },
        [data.key],
      );
      const rows = await streamToRecords(stream);
      expect(rows).toEqual([
        ["time", data.name],
        ["3", "3"],
        ["101", "10"],
        ["102", "11"],
      ]);
    });
    it("should handle non-overlapping data across domains", async () => {
      // The first channel holds times 10 to 15, and the second 13 to 18.
      const data1 = await newStoredChannel(client);
      const data2 = await newStoredChannel(client);
      const writer1 = await client.openWriter({
        start: TimeStamp.nanoseconds(10),
        channels: [data1.key],
      });
      await writer1.write({
        time: [
          TimeStamp.nanoseconds(10),
          TimeStamp.nanoseconds(11),
          TimeStamp.nanoseconds(12),
          TimeStamp.nanoseconds(13),
          TimeStamp.nanoseconds(14),
          TimeStamp.nanoseconds(15),
        ],
        [data1.key]: [1, 2, 3, 4, 5, 6],
      });
      await writer1.commit();
      await writer1.close();
      const writer2 = await client.openWriter({
        start: TimeStamp.nanoseconds(15),
        channels: [data2.key],
      });
      await writer2.write({
        time: [
          TimeStamp.nanoseconds(13),
          TimeStamp.nanoseconds(14),
          TimeStamp.nanoseconds(15),
          TimeStamp.nanoseconds(16),
          TimeStamp.nanoseconds(17),
          TimeStamp.nanoseconds(18),
        ],
        [data2.key]: [11, 12, 13, 14, 15, 16],
      });
      await writer2.commit();
      await writer2.close();
      const stream = await client.readCSV(
        { start: TimeStamp.nanoseconds(0), end: TimeStamp.nanoseconds(19) },
        [data1.key, data2.key],
      );
      const rows = await streamToRecords(stream);
      expect(rows).toEqual([
        ["time", data1.name, data2.name],
        ["10", "1", ""],
        ["11", "2", ""],
        ["12", "3", ""],
        ["13", "4", "11"],
        ["14", "5", "12"],
        ["15", "6", "13"],
        ["16", "", "14"],
        ["17", "", "15"],
        ["18", "", "16"],
      ]);
    });
    it("should handle large dataset requiring multiple iterator calls", async () => {
      const numGroups = 4;
      const samplesPerGroup = [3000, 2500, 2000, 1500]; // Different sample counts
      const channelsPerGroup = 3;

      interface GroupInfo {
        dataKeys: number[];
        baseTime: TimeStamp;
        sampleCount: number;
        intervalMs: number;
      }

      const groups: GroupInfo[] = [];
      const allDataKeys: number[] = [];

      for (let g = 0; g < numGroups; g++) {
        const dataKeys: number[] = [];
        for (let c = 0; c < channelsPerGroup; c++) {
          const data = await newStoredChannel(client);
          dataKeys.push(data.key);
          allDataKeys.push(data.key);
        }

        // Different base times and intervals to create interleaving
        const baseTime = TimeStamp.seconds(1000).add(TimeSpan.milliseconds(g * 7));
        const intervalMs = 10 + g * 3; // 10ms, 13ms, 16ms, 19ms intervals

        groups.push({
          dataKeys,
          baseTime,
          sampleCount: samplesPerGroup[g],
          intervalMs,
        });
      }

      await Promise.all(
        groups.map(async (group) => {
          const writer = await client.openWriter({
            start: group.baseTime,
            channels: group.dataKeys,
          });

          const batchSize = 500;
          for (
            let batchStart = 0;
            batchStart < group.sampleCount;
            batchStart += batchSize
          ) {
            const batchEnd = Math.min(batchStart + batchSize, group.sampleCount);
            const timestamps: TimeStamp[] = [];
            const dataArrays: number[][] = group.dataKeys.map(() => []);

            for (let i = batchStart; i < batchEnd; i++) {
              timestamps.push(
                group.baseTime.add(TimeSpan.milliseconds(i * group.intervalMs)),
              );
              group.dataKeys.forEach((_, c) => {
                dataArrays[c].push(i * 100 + c);
              });
            }

            const writeData: Record<channel.Key | "time", CrudeSeries> = {
              time: timestamps,
            };
            group.dataKeys.forEach((key, c) => {
              writeData[key] = dataArrays[c];
            });

            await writer.write(writeData);
          }
          await writer.commit();
          await writer.close();
        }),
      );
      const totalSamples = math.sum(samplesPerGroup);

      const stream = await client.readCSV(
        {
          start: TimeStamp.seconds(999),
          end: TimeStamp.seconds(1100),
        },
        allDataKeys,
      );

      const csv = await streamToString(stream);
      const lines = csv.trim().split(delimiter);

      // Header + data rows (some timestamps may align, so rows <= totalSamples)
      expect(lines.length).toBeGreaterThan(1);
      expect(lines.length).toBeLessThanOrEqual(totalSamples + 1);

      // One time column, then every data channel.
      const expectedColumns = 1 + numGroups * channelsPerGroup;
      const headerColumns = lines[0].split(",");
      expect(headerColumns).toHaveLength(expectedColumns);

      for (let i = 1; i < lines.length; i++) {
        const cols = lines[i].split(",");
        expect(cols).toHaveLength(expectedColumns);
      }

      const rows = parseCSV(csv);
      let lastTimestamp: bigint | null = null;
      for (let i = 1; i < rows.length; i++) {
        const ts = BigInt(rows[i][0]);
        if (lastTimestamp !== null) expect(ts).toBeGreaterThan(lastTimestamp);
        lastTimestamp = ts;
      }

      groups.forEach((group, g) => {
        const dataCol = 1 + g * channelsPerGroup;
        const present = rows.slice(1).filter((row) => row[dataCol] !== "");
        expect(present).toHaveLength(group.sampleCount);
      });

      // Verify some specific data integrity
      // First row should have data from at least one group
      const firstDataRow = rows[1];
      const nonEmptyValues = firstDataRow.filter((v) => v !== "");
      expect(nonEmptyValues.length).toBeGreaterThan(0);
    });
    // Writing and streaming 100k samples outlasts the default budget on a loaded
    // runner, so this spec carries its own.
    it("should handle large dense and sparse channels with correct ordering and merging", async () => {
      const denseSamples = 100_000;
      const sparseStep = 1_000;
      const sparseSamples = denseSamples / sparseStep;

      const dataFast = await newStoredChannel(client);

      const dataSlow = await newStoredChannel(client);
      const start = TimeStamp.seconds(0);
      const denseWriter = await client.openWriter({
        start,
        channels: [dataFast.key],
      });

      const maxBatchSize = 10_000;
      for (let batchStart = 1; batchStart <= denseSamples; batchStart += maxBatchSize) {
        const batchEnd = Math.min(batchStart + maxBatchSize - 1, denseSamples);
        const batchSize = batchEnd - batchStart + 1;
        const times = secondsLinspace(batchStart, batchSize);
        const data = Array.from({ length: batchSize }, (_, i) => i + batchStart);
        await denseWriter.write({ time: times, [dataFast.key]: data });
      }
      await denseWriter.commit();
      await denseWriter.close();

      const sparseWriter = await client.openWriter({
        start,
        channels: [dataSlow.key],
      });

      for (let batchStart = 1; batchStart < sparseSamples; batchStart += maxBatchSize) {
        const batchEnd = Math.min(
          batchStart + (maxBatchSize - 1) * sparseStep,
          batchStart + sparseSamples * sparseStep,
        );
        const times: TimeStamp[] = [];
        const data: number[] = [];

        for (let j = batchStart; j < batchEnd; j += sparseStep) {
          times.push(start.add(TimeSpan.seconds(j)));
          data.push(j); // arbitrary data value
        }
        await sparseWriter.write({ time: times, [dataSlow.key]: data });
      }
      await sparseWriter.commit();
      await sparseWriter.close();

      const stream = await client.readCSV(
        {
          start: TimeStamp.seconds(0),
          end: start.add(TimeSpan.seconds(denseSamples + 1)),
        },
        [dataFast.key, dataSlow.key],
      );

      const reader = stream.getReader();
      const decoder = new TextDecoder();

      let buffer = "";
      let isHeader = true;
      let totalRows = 0; // data rows only (exclude header)
      let sparseRows = 0;
      let lastTimestamp: bigint | null = null;

      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value);
        while (true) {
          const idx = buffer.indexOf(delimiter);
          if (idx === -1) break;
          const line = buffer.slice(0, idx);
          buffer = buffer.slice(idx + delimiter.length);
          if (line === "") continue;
          if (isHeader) {
            const headerCols = line.split(",");
            expect(headerCols).toEqual(["time", dataFast.name, dataSlow.name]);
            isHeader = false;
            continue;
          }

          totalRows++;
          const cols = line.split(",");
          expect(cols).toHaveLength(3);
          const [tsStr, fastValStr, slowValStr] = cols;

          expect(tsStr).not.toBe("");
          expect(fastValStr).not.toBe("");

          const ts = BigInt(tsStr);
          if (lastTimestamp !== null) expect(ts).toBeGreaterThan(lastTimestamp);
          lastTimestamp = ts;

          if (slowValStr !== "") sparseRows++;
        }
      }
      expect(totalRows).toBe(denseSamples);
      expect(sparseRows).toBe(sparseSamples);
    }, 60_000);
  });
  describe("TDMS", () => {
    it("should export the channels in the time group of a TDMS file", async () => {
      const data = await newStoredChannel(client);
      const writer = await client.openWriter({
        start: TimeStamp.seconds(1),
        channels: [data.key],
      });
      await writer.write({
        time: [TimeStamp.seconds(1), TimeStamp.seconds(2)],
        [data.key]: [10, 20],
      });
      await writer.commit();
      await writer.close();
      const stream = await client.readTDMS(
        { start: TimeStamp.seconds(0), end: TimeStamp.seconds(10) },
        [data.key],
      );
      const file = await streamToString(stream);
      expect(file.startsWith("TDSm")).toBe(true);
      expect(file).toContain(`/'time'/'${data.name}'`);
    });
  });

  describe("missing channels", () => {
    it("should throw a NotFoundError when reading CSV from a missing channel", async () => {
      await expect(
        client.readCSV({ start: 0, end: 1 }, [`missing-${id.create()}`]),
      ).rejects.toThrow(NotFoundError);
    });

    it("should throw a NotFoundError when reading TDMS from a missing channel", async () => {
      await expect(
        client.readTDMS({ start: 0, end: 1 }, [`missing-${id.create()}`]),
      ).rejects.toThrow(NotFoundError);
    });
  });
});
