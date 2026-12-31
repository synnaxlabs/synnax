// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import { test } from "vitest";
import * as z from "zod";

import { query } from "@/query";
import { space } from "@/query/space";

interface Thing extends record.Keyed<string> {
  key: string;
  name: string;
  size: number;
}

const requestZ = z.object({
  keys: z.string().array().optional(),
  minSize: z.number().optional(),
  searchTerm: z.string().optional(),
});

class Client extends query.Retriever<typeof requestZ, string, Thing> {
  constructor(cache: query.Cache) {
    const store = cache.createTable<string, Thing>({
      name: "things",
      fetch: async (keys) => keys.map((key) => ({ key, name: key, size: 1 })),
    });
    super(cache, {
      name: "thing",
      table: store,
      request: { schema: requestZ, fetch: async () => [] },
    });
  }
}

const client = new Client(new query.Cache({ openStreamer: null }));
const stableParams = { key: "a" };

test("Retriever.getCached", async ({ bench }) => {
  await bench.compare(
    bench("repeat params object (memoized route)", () => {
      client.watch(stableParams).getCached();
    }),

    bench("fresh params object per call", () => {
      client.watch({ key: "a" }).getCached();
    }),
  );
});

const N = 100;
const listTable = new query.Table<string, Thing>({
  name: "documents",
  onError: () => {},
});
const listAnswers = new space.Space<{ minSize: number }, Thing[], string, Thing>({
  name: "things",
  table: listTable,
  fetch: async () =>
    Array.from({ length: N }, (_, i) => {
      const key = `k${i}`;
      listTable.set(key, { key, name: key, size: 1 });
      return key;
    }),
  compose: (records) => records,
  matches: (record, q) => record.size >= q.minSize,
});
listAnswers.onChange({ minSize: 0 }, () => {});
await listAnswers.retrieve({ minSize: 0 });

test("frame delivery to a mounted list", async ({ bench }) => {
  let tick = 1;

  let tock = 1;

  await bench.compare(
    bench(`one batched set of ${N} entries`, () => {
      tick++;
      listTable.set(
        Array.from({ length: N }, (_, i) => {
          const key = `k${i}`;
          return { key, name: key, size: tick };
        }),
      );
    }),
    bench(`${N} per-record sets`, () => {
      tock++;
      for (let i = 0; i < N; i++) {
        const key = `k${i}`;
        listTable.set(key, { key, name: key, size: tock });
      }
    }),
  );
});

const stableQuery = { keys: ["a", "b", "c"], rangeKey: "r1", minSize: 3 };

test("hash", async ({ bench }) => {
  await bench.compare(
    bench("repeat object (memoized)", () => {
      query.hash(stableQuery);
    }),

    bench("fresh object per call", () => {
      query.hash({ keys: ["a", "b", "c"], rangeKey: "r1", minSize: 3 });
    }),
  );
});
