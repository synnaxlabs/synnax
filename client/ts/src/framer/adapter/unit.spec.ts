// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, type MultiSeries, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import type { framer } from "@/framer";
import { NotFoundError, ValidationError } from "@/index";
import { createTestClient } from "@/testutil";

const client = createTestClient();

const PSI_PER_BAR = 14.503773773020923;

const create = async (
  unit?: string,
  dataType: DataType = DataType.FLOAT64,
): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType, unit });

const at = (second: number): TimeStamp => TimeStamp.seconds(second);

/** Writes one sample at a second, in the unit when given. */
const write = async (
  ch: channel.Channel,
  second: number,
  value: number | string,
  unit?: string,
): Promise<void> =>
  await client.write(at(second), ch.key, [value], { time: [at(second)], unit });

const ALL = { start: at(0), end: at(100) };

const read = async (
  ch: channel.Channel,
  unit?: framer.UnitParams,
): Promise<MultiSeries> => await client.read(ALL, ch.key, { unit });

/** The numbers and the unit of each series, and the unit it did not convert to. */
const about = (multi: MultiSeries): (number[] | string)[][] =>
  multi.series.map((s) => {
    const numbers = Array.from(s, Number).map((v) => Number(v.toPrecision(12)));
    return s.targetUnit == null ? [numbers, s.unit] : [numbers, s.unit, s.targetUnit];
  });

const PSI = Number(PSI_PER_BAR.toPrecision(12));

describe("units", () => {
  describe("read", () => {
    it("should give the samples in the unit of the channel", async () => {
      const ch = await create("psi");
      await write(ch, 1, 5);
      await write(ch, 2, 1, "bar");
      const found = await read(ch);
      expect(about(found)).toEqual([
        [[5], "psi"],
        [[PSI], "psi"],
      ]);
      expect(found.unit).toBe("psi");
      expect(found.data).toHaveLength(2);
    });

    it("should give the samples in the unit that the caller names", async () => {
      const ch = await create("psi");
      await write(ch, 1, PSI_PER_BAR);
      expect(about(await read(ch, "BAR"))).toEqual([[[1], "bar"]]);
      expect(about(await read(ch, "kPa"))).toEqual([[[100], "kPa"]]);
    });

    it("should give the samples as they were recorded", async () => {
      const ch = await create("psi");
      await write(ch, 1, 5);
      await write(ch, 2, 1, "bar");
      const found = await read(ch, "stored");
      expect(about(found)).toEqual([
        [[5], "psi"],
        [[1], "bar"],
      ]);
      expect(() => found.data).toThrow("cannot read samples in bar and in psi");
    });

    it("should mark the samples that do not convert", async () => {
      const ch = await create("psi");
      await write(ch, 1, 2.5, "V");
      await write(ch, 2, 5);
      const found = await read(ch);
      expect(about(found)).toEqual([
        [[2.5], "V", "psi"],
        [[5], "psi"],
      ]);
      expect(found.at(0)).toBe(2.5);
      expect(() => found.data).toThrow("cannot read samples in V and in psi");
    });

    it("should give the samples of a channel with no unit as they are", async () => {
      const ch = await create();
      await write(ch, 1, 5);
      expect(about(await read(ch))).toEqual([[[5], ""]]);
      expect(about(await read(ch, "psi"))).toEqual([[[5], ""]]);
    });

    it("should give the samples from before the first unit no unit", async () => {
      const ch = await create();
      await write(ch, 1, 5);
      await client.channels.dispatch(ch.key, channel.setUnit({ unit: "psi" }));
      await write(ch, 2, 6);
      const found = await read(ch);
      expect(about(found)).toEqual([
        [[5], ""],
        [[6], "psi"],
      ]);
      expect(found.data).toEqual(new Float64Array([5, 6]));
    });

    it("should give each channel its own unit", async () => {
      const pressure = await create("psi");
      const temperature = await create("°C");
      const other = await create("psi");
      for (const ch of [pressure, temperature, other]) await write(ch, 1, 100);
      const channels = [pressure.key, temperature.key, other.key];
      const byKey = new Map([
        [pressure.key, "kPa"],
        [temperature.key, "°F"],
      ]);
      for (const unit of [byKey, Object.fromEntries(byKey)]) {
        const frame = await client.read(ALL, channels, { unit });
        expect(about(frame.get(pressure.key))).toEqual([[[689.475729317], "kPa"]]);
        expect(about(frame.get(temperature.key))).toEqual([[[212], "°F"]]);
        expect(about(frame.get(other.key))).toEqual([[[100], "psi"]]);
      }
    });

    it("should find a channel of a record by its name", async () => {
      const ch = await create("bar");
      await write(ch, 1, 1);
      const frame = await client.read(ALL, [ch.name], { unit: { [ch.name]: "psi" } });
      expect(about(frame.get(ch.name))).toEqual([[[PSI], "psi"]]);
    });

    it("should give no unit to samples that are not numbers", async () => {
      const ch = await create("psi", DataType.STRING);
      await write(ch, 1, "open");
      const [series] = (await read(ch, "bar")).series;
      expect(series.unit).toBe("");
      expect(series.targetUnit).toBeUndefined();
    });

    it("should convert the newest samples", async () => {
      const ch = await create("bar");
      await write(ch, 1, 1);
      await write(ch, 2, 2);
      const newest = await client.readLatest(ch.key, 1, { unit: "kPa" });
      expect(about(newest)).toEqual([[[200], "kPa"]]);
    });

    it("should convert the samples of a file", async () => {
      const ch = await create("bar");
      await write(ch, 1, 1);
      const csv = await client.readCSV(ALL, ch.key, { unit: "kPa" });
      expect(await new Response(csv).text()).toBe(
        `time,${ch.name}\n${at(1).nanoseconds},100\n`,
      );
    });

    it("should refuse a file with two units in one column", async () => {
      const ch = await create("psi");
      await write(ch, 1, 5);
      await write(ch, 2, 2.5, "V");
      await expect(client.readCSV(ALL, ch.key)).rejects.toThrow(
        `cannot hold samples of channel ${ch.name} in psi and in V`,
      );
    });

    it("should refuse an empty unit", async () => {
      const ch = await create("psi");
      for (const unit of [" ", { [ch.key]: "" }])
        await expect(read(ch, unit)).rejects.toThrow(
          new ValidationError("a unit cannot be empty"),
        );
    });

    it("should refuse a unit for a channel that it does not read", async () => {
      const ch = await create("psi");
      const other = await create("psi");
      await expect(read(ch, { [other.name]: "bar" })).rejects.toThrow(
        `cannot use a unit for channel ${other.name}, which is not in the list`,
      );
    });

    it("should refuse a unit for a channel that does not exist", async () => {
      const ch = await create("psi");
      await expect(read(ch, { [id.create()]: "bar" })).rejects.toThrow(NotFoundError);
    });

    it("should refuse the recorded unit for one channel", async () => {
      const ch = await create("psi");
      for (const unit of ["stored", " stored "])
        await expect(read(ch, { [ch.key]: unit })).rejects.toThrow(
          `cannot use the unit "stored" for channel ${ch.key} alone`,
        );
    });
  });

  describe("openIterator", () => {
    it("should give the samples in the unit that the caller names", async () => {
      const ch = await create("psi");
      await write(ch, 1, PSI_PER_BAR);
      await using iter = await client.openIterator(ALL, ch.key, { unit: "bar" });
      expect(await iter.seekFirst()).toBe(true);
      expect(await iter.next(TimeSpan.seconds(10))).toBe(true);
      expect(about(iter.value.get(ch.key))).toEqual([[[1], "bar"]]);
    });
  });

  describe("openStreamer", () => {
    const stream = async (
      ch: channel.Channel,
      value: number,
      unit?: string,
    ): Promise<void> => {
      await using writer = await client.openWriter({
        channels: ch.key,
        start: at(1),
        unit,
      });
      await writer.write({ time: [at(1)], [ch.key]: [value] });
    };

    it("should give the samples in the unit that the caller names", async () => {
      const ch = await create("psi");
      await using streamer = await client.openStreamer({
        channels: ch.key,
        unit: "bar",
      });
      await stream(ch, PSI_PER_BAR);
      expect(about((await streamer.read()).get(ch.key))).toEqual([[[1], "bar"]]);
    });

    it("should name a unit that a writer adds after the open", async () => {
      const ch = await create("psi");
      await using streamer = await client.openStreamer(ch.key);
      await stream(ch, 2.5, "V");
      expect(about((await streamer.read()).get(ch.key))).toEqual([[[2.5], "V", "psi"]]);
    });

    it("should keep the unit of a channel through a new label", async () => {
      const ch = await create("psi");
      const other = await create("bar");
      await using streamer = await client.openStreamer(ch.key);
      await client.channels.dispatch(
        ch.key,
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "kPa" }),
      );
      // The label is in the cache by now, and the update names only the new channel.
      const frame = streamer.read();
      await streamer.update([ch.key, other.key], { waitForAck: true });
      await stream(ch, 5);
      expect(about((await frame).get(ch.key))).toEqual([[[5], "psi"]]);
      await stream(other, 1);
      expect(about((await streamer.read()).get(other.key))).toEqual([[[1], "bar"]]);
    });

    it("should take the new unit of a channel when asked", async () => {
      const ch = await create("psi");
      await using streamer = await client.openStreamer(ch.key);
      await client.channels.dispatch(
        ch.key,
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "kPa" }),
      );
      const frame = streamer.read();
      await streamer.update(ch.key, { waitForAck: true, renewedUnits: [ch.key] });
      await stream(ch, 1, "bar");
      expect(about((await frame).get(ch.key))).toEqual([[[100], "kPa"]]);
    });
  });

  describe("openWriter", () => {
    it("should write in the unit of each channel that the caller names", async () => {
      const pressure = await create("psi");
      const temperature = await create("°C");
      const writer = await client.openWriter({
        start: at(1),
        channels: [pressure.key, temperature.key],
        unit: new Map([[pressure.key, "bar"]]),
      });
      await writer.write({
        time: [at(1)],
        [pressure.key]: [1],
        [temperature.key]: [20],
      });
      await writer.close();
      expect(about(await read(pressure, "stored"))).toEqual([[[1], "bar"]]);
      expect(about(await read(temperature, "stored"))).toEqual([[[20], "°C"]]);
      expect((await client.channels.retrieve(pressure.key)).unit).toBe("psi");
    });

    it("should refuse a copy in another unit until the caller names it", async () => {
      const [source, target] = [await create("psi"), await create("psi")];
      await write(source, 1, PSI_PER_BAR);
      const data = await read(source, "kPa");
      const time = [at(1)];
      const error = `the samples are in kPa and channel ${target.name} is in psi: pass unit: "kPa"`;
      await expect(client.write(at(1), target.key, data, { time })).rejects.toThrow(
        error,
      );
      const writer = await client.openWriter({ start: at(1), channels: target.key });
      await expect(writer.write({ time, [target.key]: data })).rejects.toThrow(error);
      await writer.close();
      await client.write(at(1), target.key, data, { time, unit: "kPa" });
      expect(about(await read(target))).toEqual([[[PSI], "psi"]]);
    });

    it("should leave out channels with no numbers from one unit for all", async () => {
      const pressure = await create("psi");
      const state = await create(undefined, DataType.STRING);
      await client.write(
        at(1),
        { time: [at(1)], [pressure.key]: [1], [state.key]: ["open"] },
        { unit: "bar" },
      );
      expect(about(await read(pressure, "stored"))).toEqual([[[1], "bar"]]);
      const { units } = await client.channels.retrieve(state.key);
      expect(units ?? {}).toEqual({});
    });

    it("should refuse to write in the recorded unit", async () => {
      const ch = await create("psi");
      await expect(write(ch, 1, 5, "stored")).rejects.toThrow(
        'cannot write samples in the unit "stored"',
      );
    });
  });
});
