// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, type MultiSeries, Series, TimeRange, uuid } from "@synnaxlabs/x";
import { describe, expect, expectTypeOf, it, test } from "vitest";

import { channel } from "@/channel";
import { NotFoundError, ValidationError } from "@/errors";
import { framer } from "@/framer";

// More series than a call takes as arguments.
const MANY = 200_000;

// Returns a frame of MANY series of channel 12, each over the time range.
const createMany = (tr: TimeRange): framer.Frame => {
  const f = new framer.Frame();
  const s = new Series({ data: new Float32Array([1]), timeRange: tr });
  for (let i = 0; i < MANY; i++) f.push(12, s);
  return f;
};

/** Builds a Float32 series of the data over `[start, end]`. */
const seriesOf = (data: number[], [start, end]: [number, number]): Series =>
  new Series({ data: new Float32Array(data), timeRange: new TimeRange(start, end) });

/** Builds a frame with one Float32 series per `[key, data, [start, end]]` entry. */
const frameOf = (entries: [number, number[], [number, number]][]): framer.Frame =>
  new framer.Frame(
    new Map(entries.map(([key, data, range]) => [key, [seriesOf(data, range)]])),
  );

/** Builds a frame of channels 12 and 13 with the same samples over two time ranges. */
const createTwo = (): framer.Frame =>
  frameOf([
    [12, [1, 2, 3], [40, 50000]],
    [13, [1, 2, 3], [500, 50001]],
  ]);

describe("framer.Frame", () => {
  describe("construction", () => {
    describe("valid", () => {
      const SERIES = new Series({ data: new Float32Array([1, 2, 3]) });

      test.each<[string, channel.PrimitiveParams, Series | Series[], number, string]>([
        ["names", ["a", "b"], [SERIES, SERIES], 6, "name"],
        ["keys", [12, 13], [SERIES, SERIES], 6, "key"],
        ["a name and a list", "a", [SERIES], 3, "name"],
        ["a key and a list", 12, [SERIES], 3, "key"],
        ["a name and one series", "a", SERIES, 3, "name"],
        ["a key and one series", 12, SERIES, 3, "key"],
      ])("from %s", (_, columns, series, length, colType) => {
        const f = new framer.Frame(columns, series);
        expect(f.length).toEqual(length);
        expect(f.colType).toEqual(colType);
      });

      describe("payload parsing", () => {
        it("should correctly parse a series payload", () => {
          const f = new framer.Frame({
            keys: [12],
            series: [{ dataType: new DataType("float32"), data: new ArrayBuffer(12) }],
          });
          expect(f.length.valueOf()).toEqual(3);
          expect(f.columns.length).toEqual(1);
          expect(f.series.length).toEqual(1);
        });

        it("should keep the clock of each series", () => {
          const f = new framer.Frame({
            keys: [12],
            series: [{ dataType: "float32", data: new ArrayBuffer(4), clock: 7 }],
          });
          expect(f.series[0].clock).toEqual(7);
        });

        it("should correctly parse a series with null data", () => {
          const f = new framer.Frame({
            keys: [12],
            series: [{ dataType: "float32", data: null }],
          });
          expect(f.length.valueOf()).toEqual(0);
          expect(f.columns.length).toEqual(1);
          expect(f.series.length).toEqual(1);
        });

        it("should read a byte view in a series payload as raw bytes", () => {
          const f = new framer.Frame({
            keys: [12],
            series: [{ dataType: "float32", data: new Uint8Array(8) }],
          });
          expect(f.length.valueOf()).toEqual(2);
        });
      });

      test("from record", () => {
        const f = new framer.Frame({
          a: new Series({ data: new Float32Array([1, 2, 3]) }),
        });
        expect(f.length.valueOf()).toEqual(3);
        expect(f.columns.length).toEqual(1);
        expect(f.series.length).toEqual(1);
      });

      test("from a record, keying a column only by text that holds only digits", () => {
        const data = new Series({ data: new Float32Array([1]) });
        expect(new framer.Frame({ 12: data }).columns).toEqual([12]);
        expect(new framer.Frame({ "2024_run.pressure": data }).columns).toEqual([
          "2024_run.pressure",
        ]);
      });

      test("from map", () => {
        const f = new framer.Frame(
          new Map([[12, new Series({ data: new Float32Array([1, 2, 3]) })]]),
        );
        expect(f.length).toEqual(3);
        expect(f.columns.length).toEqual(1);
        expect(f.series.length).toEqual(1);
      });
    });

    describe("invalid", () => {
      test("mismatched lengths", () => {
        expect(
          () =>
            new framer.Frame(
              ["a", "b", "c"],
              [
                new Series({ data: new Float32Array([1, 2, 3]) }),
                new Series({ data: new Float32Array([1, 2, 3]) }),
              ],
            ),
        ).toThrow();
      });
    });

    it("should construct from a map of more series than a call takes", () => {
      const s = new Series({ data: new Float32Array([1]) });
      const f = new framer.Frame(
        new Map([[12, Array.from({ length: MANY }, () => s)]]),
      );
      expect(f.series).toHaveLength(MANY);
      expect(f.columns).toHaveLength(MANY);
    });
  });

  describe("push", () => {
    it("should push a frame of more series than a call takes", () => {
      const f = new framer.Frame();
      f.push(createMany(new TimeRange(40, 50)));
      expect(f.series).toHaveLength(MANY);
      expect(f.columns).toHaveLength(MANY);
    });
  });

  describe("channel objects", () => {
    // DATA is in a folder, so its name is not its path. OTHER is in no folder.
    const DATA = channel.payloadZ.parse({
      key: 12,
      name: "data",
      dataType: DataType.FLOAT32,
      group: uuid.create(),
      path: "folder.data",
    });
    const OTHER = channel.payloadZ.parse({
      key: 13,
      name: "other",
      dataType: DataType.FLOAT32,
    });
    const PATHLESS = { ...DATA, path: undefined };
    const UNKEYED = { ...DATA, key: 0 };
    const byName = (): framer.Frame =>
      new framer.Frame({
        // A channel at the top has the name of DATA.
        data: seriesOf([7, 8, 9], [1, 2]),
        "folder.data": seriesOf([1, 2, 3], [40, 50000]),
        other: seriesOf([4, 5, 6], [500, 50001]),
      });

    describe.each([
      ["key", createTwo],
      ["name", byName],
    ])("in a frame keyed by %s", (_, create) => {
      it("should get the series of one channel", () => {
        const series = create().get(DATA);
        expectTypeOf(series).toEqualTypeOf<MultiSeries>();
        expect(Array.from(series)).toEqual([1, 2, 3]);
      });

      it("should get a frame of a list of channels", () => {
        const frame = create().get([DATA]);
        expectTypeOf(frame).toEqualTypeOf<framer.Frame>();
        expect(frame.columns).toEqual([create === byName ? "folder.data" : 12]);
      });

      it("should give the time range of the channel", () => {
        expect(create().timeRange(DATA)).toEqual(new TimeRange(40, 50000));
      });

      it("should tell whether it has the channel", () => {
        const frame = create().get([DATA]);
        expect(frame.has(DATA)).toBe(true);
        expect(frame.has(OTHER)).toBe(false);
      });

      it("should push series of the channel", () => {
        const frame = create();
        frame.push(DATA, seriesOf([4], [50000, 50001]));
        expect(Array.from(frame.get(DATA))).toEqual([1, 2, 3, 4]);
      });

      it("should look up the channel for its time", () => {
        expect(() => create().time(DATA)).toThrow(NotFoundError);
      });
    });

    it("should get a list that mixes objects, keys, and names", () => {
      expect(createTwo().get([DATA, 13]).columns).toEqual([12, 13]);
      expect(byName().get([DATA, "other"]).columns).toEqual(["folder.data", "other"]);
    });

    it("should find a channel in no folder by its name in a frame keyed by name", () => {
      expect(OTHER.path).toBeUndefined();
      expect(Array.from(byName().get(OTHER))).toEqual([4, 5, 6]);
    });

    it("should find a column whose name is in another Unicode form", () => {
      const ch = { ...DATA, path: "Caf\u00E9.data" };
      const frame = new framer.Frame({
        "Cafe\u0301.data": seriesOf([1, 2, 3], [40, 50000]),
      });
      expect(frame.has(ch)).toBe(true);
      expect(Array.from(frame.get(ch))).toEqual([1, 2, 3]);
      expect(frame.get([ch]).columns).toEqual(["Cafe\u0301.data"]);
    });

    it("should key an empty frame by key", () => {
      const frame = new framer.Frame();
      frame.push(PATHLESS, seriesOf([1], [0, 1]));
      expect(frame.columns).toEqual([12]);
    });

    const LOOKUPS: [string, (f: framer.Frame, ch: channel.Payload) => unknown][] = [
      ["get", (f, ch) => f.get(ch)],
      ["get of a list", (f, ch) => f.get([ch])],
      ["time", (f, ch) => f.time(ch)],
      ["timeRange", (f, ch) => f.timeRange(ch)],
      ["has", (f, ch) => f.has(ch)],
      ["push", (f, ch) => f.push(ch)],
    ];

    it.each(LOOKUPS)("should refuse a channel with no key in %s", (_, call) => {
      expect(() => call(createTwo(), UNKEYED)).toThrow(ValidationError);
    });

    it.each(LOOKUPS)(
      "should refuse a channel in a folder with no path in %s of a frame keyed by name",
      (_, call) => {
        expect(() => call(byName(), PATHLESS)).toThrow(
          new ValidationError(
            'Channel "data" is in a folder and holds no path, and the frame names its ' +
              "columns by path. Retrieve the channel with includePath, use the name " +
              "that the read used, or read by key.",
          ),
        );
      },
    );
  });

  describe("vertical", () => {
    it("should return false if a key has more than one array", () => {
      const f = new framer.Frame(
        new Map([
          [12, [new Series({ data: new Float32Array([1, 2, 3]) })]],
          [
            13,
            [
              new Series({ data: new Float32Array([1, 2, 3]) }),
              new Series({ data: new Float32Array([1, 2, 3]) }),
            ],
          ],
        ]),
      );
      expect(f.isVertical).toEqual(false);
    });
  });

  describe("horizontal", () => {
    it("should return false if there is more than one key", () => {
      const f = new framer.Frame(
        new Map([
          [12, [new Series({ data: new Float32Array([1, 2, 3]) })]],
          [13, [new Series({ data: new Float32Array([1, 2, 3]) })]],
        ]),
      );
      expect(f.isHorizontal).toEqual(false);
    });
  });

  describe("weaklyAligned", () => {
    it("should return true if all keys have the same time range", () => {
      const f = frameOf([
        [12, [1, 2, 3], [500, 50000]],
        [13, [1, 2, 3], [500, 50000]],
      ]);
      expect(f.isWeaklyAligned).toEqual(true);
    });

    it("should return false if any key has a different time range", () => {
      const f = frameOf([
        [12, [1, 2, 3], [500, 50000]],
        [13, [1, 2, 3], [500, 50001]],
      ]);
      expect(f.isWeaklyAligned).toEqual(false);
    });
  });

  describe("timeRange", () => {
    describe("no key provided", () => {
      it("should return the maximum time range of the frame", () => {
        const f = createTwo();
        expect(f.timeRange()).toEqual(new TimeRange(40, 50001));
      });

      it("should return the time range of more series than a call takes", () => {
        const tr = new TimeRange(40, 50);
        expect(createMany(tr).timeRange()).toEqual(tr);
      });
    });

    describe("key provided", () => {
      it("should return the time range of the key", () => {
        const f = new framer.Frame({
          a: seriesOf([1, 2, 3], [40, 50000]),
          b: seriesOf([1, 2, 3], [500, 50001]),
        });
        expect(f.timeRange("a")).toEqual(new TimeRange(40, 50000));
      });
    });

    describe("filter", () => {
      it("should return a frame filtered on a particular condition", () => {
        const f = createTwo();
        expect(f.filter((k) => k === 12).columns).toEqual([12]);
      });
    });
  });

  describe("toPayload", () => {
    it("should return the frame as framer.FramePayload", () => {
      const f = createTwo();
      const pld = f.toPayload();
      expect(pld.keys).toEqual([12, 13]);
      expect(pld.series?.[0].data.byteLength).toEqual(12);
    });

    it("should send only the bytes inside a series' view", () => {
      const data = new Float32Array([1, 2, 3, 4]).subarray(1, 3);
      const pld = new framer.Frame(12, new Series({ data })).toPayload();
      expect(Array.from(new Float32Array(pld.series[0].data))).toEqual([2, 3]);
    });

    it("should keep the clock of each series", () => {
      const s = new Series({ data: new Float32Array([1]), clock: 7 });
      expect(new framer.Frame(12, s).toPayload().series[0].clock).toEqual(7);
    });

    it("should leave out the clock of a series that has none", () => {
      const s = new Series({ data: new Float32Array([1]) });
      expect(new framer.Frame(12, s).toPayload().series[0].clock).toBeUndefined();
    });
  });

  describe("latest", () => {
    it("should return the latest sample from each column in the frame", () => {
      const f = createTwo();
      expect(f.latest()).toEqual({ 12: 3, 13: 3 });
    });
    it("should return the latest sample for each col in the frame - even with multiple series per col", () => {
      const f = new framer.Frame(
        new Map([
          [12, [seriesOf([1, 2, 3], [40, 50000]), seriesOf([4, 5, 6], [40, 50000])]],
          [13, [seriesOf([1, 2, 3], [500, 50001]), seriesOf([4, 5, 7], [500, 50001])]],
        ]),
      );
      expect(f.latest()).toEqual({ 12: 6, 13: 7 });
    });

    it("should not add a key if no samples exist for the channel", () => {
      const f = new framer.Frame(
        new Map([
          [12, [seriesOf([1, 2, 3], [40, 50000])]],
          [13, [seriesOf([1, 2, 3], [500, 50001])]],
          [14, []],
        ]),
      );
      expect(f.latest()).toEqual({ 12: 3, 13: 3 });
    });
  });

  describe("sample access", () => {
    it("should return the sample at the given index", () => {
      const f = createTwo();
      expect(f.get(12).at(0)).toEqual(1);
    });
  });

  describe("at", () => {
    it("should return the sample at the given index", () => {
      const f = createTwo();
      expect(f.at(0)).toEqual({ 12: 1, 13: 1 });
    });
    it("should throw an error if required is true and the index is out of bounds", () => {
      const f = createTwo();
      expect(() => f.at(3, true)).toThrow();
    });
    it("should return undefined if required is false and the index is out of bounds", () => {
      const f = frameOf([
        [12, [1, 2, 3], [40, 50000]],
        [13, [1, 2], [500, 50001]],
      ]);
      expect(f.at(2)).toEqual({ 12: 3, 13: undefined });
    });
  });

  describe("digest", () => {
    it("should return digest information about the frame", () => {
      const s1 = seriesOf([1, 2, 3], [40, 50000]);
      const s2 = seriesOf([4, 5, 6], [50001, 60000]);
      const s3 = seriesOf([7, 8, 9], [500, 50001]);
      const f = new framer.Frame(
        new Map([
          [12, [s1, s2]],
          [13, [s3]],
        ]),
      );
      const digest = f.digest;
      expect(Object.keys(digest)).toEqual(["12", "13"]);
      expect(digest[12].length).toEqual(2);
      expect(digest[13].length).toEqual(1);
      expect(digest[12][0]).toEqual(s1.digest);
      expect(digest[12][1]).toEqual(s2.digest);
      expect(digest[13][0]).toEqual(s3.digest);
    });

    it("should return digest information about a frame keyed by name", () => {
      const s1 = seriesOf([1, 2, 3], [40, 50000]);
      const s2 = seriesOf([4, 5, 6], [500, 50001]);
      const f = new framer.Frame({ a: s1, b: s2 });
      expect(f.digest).toEqual({ a: [s1.digest], b: [s2.digest] });
    });

    it.each(["constructor", "__proto__"])(
      "should return digest information about a channel named %s",
      (name) => {
        const s = seriesOf([1, 2, 3], [40, 50000]);
        const { digest } = new framer.Frame([name], [s]);
        expect(Object.keys(digest)).toEqual([name]);
        expect(digest[name]).toEqual([s.digest]);
      },
    );
  });

  describe("forEachUnique", () => {
    it("should iterate over all unique columns in the frame", () => {
      const f = frameOf([
        [12, [1, 2, 3], [1, 2]],
        [13, [4, 5, 6], [4, 6]],
        [14, [7, 8, 9], [7, 9]],
      ]);
      f.push(12, seriesOf([10, 11, 12], [10, 12]));
      f.push(13, seriesOf([13, 14, 15], [13, 15]));
      f.push(14, seriesOf([7, 8, 9], [7, 9]));
      const firstValues = new Set<number>();
      f.forEachUnique((_, ms) => {
        firstValues.add(ms.at(0) as number);
      });
      expect(firstValues).toEqual(new Set([1, 4, 7]));
    });
    it("should get all data from the frame", () => {
      const f = frameOf([[12, [1, 2, 3], [1, 2]]]);
      f.push(12, seriesOf([10, 11, 12], [10, 12]));
      f.push(13, seriesOf([13, 14, 15], [13, 15]));
      const data: number[] = [];
      f.forEachUnique((key, ms) => {
        if (key !== 12) return;
        for (let i = 0; i < ms.length; i++) data.push(ms.at(i, true) as number);
      });
      expect(data).toEqual([1, 2, 3, 10, 11, 12]);
    });
    it("should allow use of an index parameter", () => {
      const f = frameOf([[12, [1, 2, 3], [1, 2]]]);
      f.push(12, seriesOf([10, 11, 12], [10, 12]));
      f.push(13, seriesOf([13, 14, 15], [13, 15]));
      let currentIndex = 0;
      f.forEachUnique((_, __, i) => {
        expect(i).toEqual(currentIndex);
        currentIndex++;
      });
      expect(currentIndex).toEqual(2);
    });
  });
  describe("mapFilter", () => {
    type MapFn = Parameters<framer.Frame["mapFilter"]>[0];

    it.each<[string, MapFn, number[]]>([
      ["drop the items it does not keep", (k, s) => [k, s, k !== 13], [12, 14]],
      ["drop every item", (k, s) => [k, s, false], []],
      ["keep every item", (k, s) => [k, s, true], [12, 13, 14]],
      ["pass the index", (k, s, i) => [k, s, i === 1], [13]],
      ["map keys", (k, s) => [Number(k) + 100, s, true], [112, 113, 114]],
      [
        "map and drop at once",
        (k, s) => [Number(k) + 1, s, Number(k) % 2 === 0],
        [13, 15],
      ],
    ])("should %s", (_, map, columns) => {
      const f = frameOf([
        [12, [1, 2, 3], [40, 50000]],
        [13, [4, 5, 6], [500, 50001]],
        [14, [7, 8, 9], [600, 60000]],
      ]);
      const result = f.mapFilter(map);
      expect(result.columns).toEqual(columns);
      expect(result.series).toHaveLength(columns.length);
    });

    it("should map series to new series", () => {
      const f = frameOf([[12, [1, 2, 3], [40, 50000]]]);
      const mapped = f.mapFilter((k, arr) => {
        const newData = new Float32Array(arr.length);
        for (let j = 0; j < arr.length; j++) newData[j] = (arr.at(j) as number) * 2;
        const newArr = new Series({
          data: newData,
          timeRange: arr.timeRange,
        });
        return [k, newArr, true];
      });
      expect(mapped.get(12).at(0)).toEqual(2);
      expect(mapped.get(12).at(1)).toEqual(4);
      expect(mapped.get(12).at(2)).toEqual(6);
    });

    it("should handle empty frames", () => {
      const f = new framer.Frame();
      const result = f.mapFilter((k, arr) => [k, arr, true]);
      expect(result.columns).toEqual([]);
      expect(result.series.length).toEqual(0);
    });

    it("should work with string keys", () => {
      const f = new framer.Frame({
        a: seriesOf([1, 2, 3], [40, 50000]),
        b: seriesOf([4, 5, 6], [500, 50001]),
        c: seriesOf([7, 8, 9], [600, 60000]),
      });
      const result = f.mapFilter((k, arr) => {
        const newKey = k === "a" ? "x" : k;
        const keep = k === "a" || k === "c";
        return [newKey, arr, keep];
      });
      expect(result.columns).toEqual(["x", "c"]);
      expect(result.series.length).toEqual(2);
    });

    it("should handle frames with multiple series per channel", () => {
      const f = new framer.Frame(
        new Map([
          [12, [seriesOf([1, 2, 3], [40, 50000]), seriesOf([4, 5, 6], [50001, 60000])]],
          [13, [seriesOf([7, 8, 9], [500, 50001])]],
        ]),
      );
      const result = f.mapFilter((k, arr) => [k, arr, k === 12]);
      expect(result.columns).toEqual([12, 12]);
      expect(result.series.length).toEqual(2);
    });
  });
});
