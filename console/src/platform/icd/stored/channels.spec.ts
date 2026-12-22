// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

describe("ICD.Stored", () => {
  describe("bindingsOf", () => {
    const [a, a2, b, c, g, i] = Array.from({ length: 6 }, () => uuid.create());
    // 1 and 4 are on index 10, 5 on index 20, 2 is virtual, and 10 is an index.
    const stored = new Map<channel.Key, ICD.Stored.Channel>([
      [1, { dataType: "float64", index: 10 }],
      [2, { dataType: "string", index: 0 }],
      [4, { dataType: "int32", index: 10 }],
      [5, { dataType: "float64", index: 20 }],
      [10, { dataType: "timestamp", index: 10 }],
    ]);
    const channelsOf = (
      fields: {
        key: string;
        pointer: string;
        type: "float" | "integer" | "string" | "timestamp";
        scale?: number;
        timeFormat?: "unix_ms";
      }[],
      written = new Set<channel.Key>(),
      index: channel.Key = 0,
    ) =>
      ICD.Stored.bindingsOf(
        { "/a": 1, "/b": 2, "/gone": 3, "/i": 4, "/o": 5, "/t": 10 },
        fields.map((f) => icd.jsonFieldZ.parse({ name: "field", ...f })),
        written,
        stored,
        index,
      ).map(({ field, channel }) => [field, channel]);

    it("should bind each field to the channel stored for its pointer", () => {
      const written = new Set<channel.Key>();
      expect(
        channelsOf(
          [
            { key: a, pointer: "/a", type: "float" },
            { key: b, pointer: "/b", type: "string" },
          ],
          written,
        ),
      ).toEqual([
        [a, 1],
        [b, 2],
      ]);
      expect(written).toEqual(new Set([1, 2]));
    });

    it("should bind a text field to the channel stored at its key", () => {
      const field = icd.textFieldZ.parse({
        key: c,
        name: "level",
        encoding: "delimited",
        position: 1,
      });
      expect(
        ICD.Stored.bindingsOf({ [c]: 1 }, [field], new Set(), stored).map(
          ({ field, channel }) => [field, channel],
        ),
      ).toEqual([[c, 1]]);
    });

    it("should bind no channel for a pointer with no stored channel", () => {
      expect(channelsOf([{ key: c, pointer: "/c", type: "float" }])).toEqual([[c, 0]]);
    });

    it("should bind no channel that another binding writes", () => {
      expect(
        channelsOf(
          [
            { key: a, pointer: "/a", type: "float" },
            { key: a2, pointer: "/a", type: "float" },
          ],
          new Set(),
        ),
      ).toEqual([
        [a, 1],
        [a2, 0],
      ]);
      expect(
        channelsOf([{ key: a, pointer: "/a", type: "float" }], new Set([1])),
      ).toEqual([[a, 0]]);
    });

    it("should bind no channel whose data type the kind does not convert to", () => {
      expect(channelsOf([{ key: a, pointer: "/a", type: "string" }])).toEqual([[a, 0]]);
    });

    it("should bind a scaled field to a float channel only", () => {
      expect(
        channelsOf([
          { key: a, pointer: "/a", type: "integer", scale: 2 },
          { key: i, pointer: "/i", type: "integer", scale: 2 },
        ]),
      ).toEqual([
        [a, 1],
        [i, 0],
      ]);
    });

    it("should bind no channel whose data type is unknown", () => {
      expect(channelsOf([{ key: g, pointer: "/gone", type: "float" }])).toEqual([
        [g, 0],
      ]);
    });

    it("should bind no channel on another index than the message's", () => {
      expect(
        channelsOf([{ key: a, pointer: "/o", type: "float" }], new Set(), 10),
      ).toEqual([[a, 0]]);
    });

    it("should bind no index channel, even to a timestamp field", () => {
      expect(
        channelsOf(
          [{ key: a, pointer: "/t", type: "timestamp", timeFormat: "unix_ms" }],
          new Set(),
          10,
        ),
      ).toEqual([[a, 0]]);
    });

    it("should bind a virtual channel whatever the index of the message", () => {
      expect(
        channelsOf([{ key: b, pointer: "/b", type: "string" }], new Set(), 20),
      ).toEqual([[b, 2]]);
    });

    it("should keep the fields of one call on the index of the first that binds", () => {
      expect(
        channelsOf([
          { key: a, pointer: "/a", type: "float" },
          { key: g, pointer: "/o", type: "float" },
        ]),
      ).toEqual([
        [a, 1],
        [g, 0],
      ]);
    });
  });

  describe("indexOf", () => {
    const [time, f] = [uuid.create(), uuid.create()];
    const stored = new Map<channel.Key, ICD.Stored.Channel>([
      [1, { dataType: "float64", index: 20 }],
      [10, { dataType: "timestamp", index: 10 }],
    ]);
    const message = (bindings: [string, channel.Key][]) => ({
      time,
      bindings: bindings.map(([field, channel]) => ({ field, channel })),
    });

    it("should return the index channel of the time field before the index of an earlier field", () => {
      expect(
        ICD.Stored.indexOf(
          message([
            [f, 1],
            [time, 10],
          ]),
          stored,
        ),
      ).toBe(10);
    });

    it("should return the index of the first bound channel without a time index", () => {
      expect(ICD.Stored.indexOf(message([[f, 1]]), stored)).toBe(20);
    });

    it("should return 0 when no bound channel is known", () => {
      expect(ICD.Stored.indexOf(message([[f, 99]]), stored)).toBe(0);
    });
  });

  describe("messagesAt", () => {
    it("should return the keys of the messages stored at a source", () => {
      const message = uuid.create();
      expect(
        ICD.Stored.messagesAt(
          {
            [ICD.Stored.key("plant#oven-1", message)]: {},
            [ICD.Stored.key("plant#oven-2", uuid.create())]: {},
          },
          "plant#oven-1",
        ),
      ).toEqual([message]);
    });

    it("should not read a legacy key that ends in a record key", () => {
      const recordKey = uuid.create();
      const stored = { [`plant#${recordKey}`]: {}, "plant#oven#1": {} };
      expect(ICD.Stored.messagesAt(stored, `plant#${recordKey}`)).toEqual([]);
      expect(ICD.Stored.messagesAt(stored, "plant#")).toEqual([]);
      expect(ICD.Stored.messagesAt(stored, "plant#oven")).toEqual([]);
    });
  });

  describe("sources", () => {
    const [m1, m2] = [uuid.create(), uuid.create()];
    const props = (index: channel.Key, channels: Record<string, channel.Key>) => ({
      index,
      channels,
    });
    const read = (message: string, bound: channel.Key[] = []) =>
      icd.readMessageZ.parse({
        message,
        bindings: bound.map((channel) => ({ field: uuid.create(), channel })),
      });
    const source = (messages: icd.ReadMessage[]): ICD.Stored.Source => ({
      key: "t",
      messages,
    });

    describe("of", () => {
      it("should return the channels stored under the key of the message", () => {
        const own = props(1, { "/a": 2 });
        expect(
          ICD.Stored.of({ [ICD.Stored.key("t", m1)]: own }, source([read(m1, [2])]), 0),
        ).toBe(own);
      });
    });

    describe("channels", () => {
      it("should merge the channels of the source, with the message first", () => {
        expect(
          ICD.Stored.channels(
            {
              [ICD.Stored.key("t", m2)]: props(1, { "/b": 4, "/c": 5 }),
              [ICD.Stored.key("t", m1)]: props(1, { "/c": 6 }),
              [ICD.Stored.key("u", m1)]: props(1, { "/d": 7 }),
            },
            source([read(m1)]),
            m1,
          ),
        ).toEqual({ "/b": 4, "/c": 6 });
      });

      it("should leave the channels of a later read with that read", () => {
        expect(
          ICD.Stored.channels(
            {
              [ICD.Stored.key("t", m1)]: props(1, { "/a": 2 }),
              [ICD.Stored.key("t", m2)]: props(1, { "/b": 3 }),
            },
            source([read(m1), read(m2)]),
            m1,
          ),
        ).toEqual({ "/a": 2 });
      });

      it("should merge no channels under the legacy key", () => {
        expect(
          ICD.Stored.channels({ t: props(1, { "/a": 2 }) }, source([read(m1)]), m1),
        ).toEqual({});
      });

      it("should merge no channels of a topic that extends the topic", () => {
        expect(
          ICD.Stored.channels(
            {
              [ICD.Stored.key("a/", m1)]: props(1, { "/a": 2 }),
              "a/#": props(1, { "/b": 3 }),
              [ICD.Stored.key("a/#", m2)]: props(1, { "/c": 4 }),
            },
            { key: "a/", messages: [read(m1)] },
            m1,
          ),
        ).toEqual({ "/a": 2 });
      });

      it("should merge no channels of a record whose key extends the key", () => {
        expect(
          ICD.Stored.channels(
            {
              [ICD.Stored.key("t#a", m1)]: props(1, { "/a": 2 }),
              [ICD.Stored.key("t#a#b", m2)]: props(1, { "/b": 3 }),
            },
            { key: "t#a", messages: [read(m1)] },
            m1,
          ),
        ).toEqual({ "/a": 2 });
      });
    });
  });
});
