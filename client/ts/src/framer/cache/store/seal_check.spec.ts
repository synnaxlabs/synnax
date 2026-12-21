// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { block as cacheBlock } from "@/framer/cache/block";
import { store as cacheStore } from "@/framer/cache/store";
import { alignmentOf } from "@/framer/cache/testutil";

const seconds = (s: number): TimeStamp => TimeStamp.seconds(s);

describe("Check: the seal of a streamed block", () => {
  it("should seal a passed data block as complete when its clock's stamps cover part of its tile", () => {
    const now = (): TimeStamp => seconds(1000);
    const index = 1;
    const data = 2;
    const store = new cacheStore.Store({ now });
    // The index's stamp block holds stamps up to 30 s, short of the tile's end.
    const stamps = new cacheBlock.Raw(index, 0, now);
    stamps.fill(
      [
        new Series({
          data: new BigInt64Array([seconds(10).valueOf(), seconds(20).valueOf()]),
          dataType: DataType.TIMESTAMP,
          alignment: alignmentOf(0, 0),
          timeRange: new TimeRange(seconds(10), seconds(20).add(1n)),
          clock: index,
        }),
      ],
      seconds(30),
      [index],
    );
    store.set(cacheBlock.rawKey(index, 0), stamps);
    const piece = (tile: number, at: number, value: number): Series =>
      new Series({
        data: new Float32Array([value]),
        alignment: alignmentOf(tile, 0),
        timeRange: new TimeRange(seconds(at), seconds(at).add(1n)),
        clock: index,
      });
    // The data channel streams a sample into tile 0, then moves on to tile 1, which
    // seals tile 0 as passed.
    const first = store.raw(data, 0);
    store.append(first, piece(0, 10, 1), true);
    store.append(store.raw(data, 1), piece(1, 70, 2), true);
    expect(first.joined).toBe(false);
    // Each sample keeps its Core alignment, so the seal needs no stamp of the clock.
    expect(first.covers(first.range)).toBe(true);
    expect(first.fetchedOf(index).map((s) => s.alignment)).toEqual([alignmentOf(0, 0)]);
    // The stamps stay short of the tile's end, so a read fetches the rest of them.
    expect(stamps.covers(stamps.range)).toBe(false);
  });
});
