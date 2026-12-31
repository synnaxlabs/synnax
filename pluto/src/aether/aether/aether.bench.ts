// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { alamos } from "@synnaxlabs/alamos";
import { TimeStamp } from "@synnaxlabs/x";
import { test, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";

const MockSender = {
  send: vi.fn(),
};

const shouldNotCallCreate = () => {
  throw new Error("should not call create");
};

const complexSchema = z.object({
  id: z.string(),
  value: z.number(),
  metadata: z.object({
    timestamp: z.number(),
    tags: z.array(z.string()),
    config: z.record(z.string(), z.union([z.string(), z.number(), z.boolean()])),
  }),
  status: z.enum(["active", "inactive", "pending"]),
});

type Status = z.infer<typeof complexSchema>["status"];

const ROOT_TIME = aether.createContextKey<number>("rootTime");
const ROOT_VALUE = aether.createContextKey<number>("rootValue");
const L1_VALUE = aether.createContextKey<number>("l1Value");
const L2_VALUE = aether.createContextKey<number>("l2Value");
const L1_STATUS = aether.createContextKey<Status>("l1Status");
const L2_STATUS = aether.createContextKey<Status>("l2Status");

class BenchRoot extends aether.Composite<typeof complexSchema, {}, BenchL1> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    ctx.set(ROOT_TIME, TimeStamp.now().milliseconds);
    ctx.set(ROOT_VALUE, this.state.value);
  }
}

class BenchL1 extends aether.Composite<typeof complexSchema, {}, BenchL2> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    const rootValue = ctx.getOptional(ROOT_VALUE) ?? 0;
    ctx.set(L1_VALUE, rootValue * 2);
    ctx.set(L1_STATUS, this.state.status);
  }
}

class BenchL2 extends aether.Composite<typeof complexSchema, {}, BenchL3> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    const l1Value = ctx.getOptional(L1_VALUE) ?? 0;
    ctx.set(L2_VALUE, l1Value * 1.5);
    ctx.set(L2_STATUS, this.state.status);
  }
}

class BenchL3 extends aether.Leaf<typeof complexSchema, { computedValue: number }> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    const l2Value = ctx.getOptional(L2_VALUE) ?? 0;
    this.internal.computedValue = l2Value + this.state.value;
  }
}

// Sparse-subscription variant: same tree shape, but the intermediate levels are pure
// structure (they neither read nor publish context) and only ~1/15 of the leaves read
// the root's value. A root update therefore re-runs only those subscribers, not the
// whole subtree — the case the broadcast model could not exploit.
class SparseRoot extends aether.Composite<typeof complexSchema, {}, SparseMid> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    ctx.set(ROOT_VALUE, this.state.value);
  }
}

class SparseMid extends aether.Composite<
  typeof complexSchema,
  {},
  SparseMid | SparseLeaf
> {
  override schema = complexSchema;
}

class SparseLeaf extends aether.Leaf<typeof complexSchema, { computedValue: number }> {
  override schema = complexSchema;
  override afterUpdate(ctx: aether.Context): void {
    if (this.state.value % 15 !== 0) return;
    this.internal.computedValue = ctx.getOptional(ROOT_VALUE) ?? 0;
  }
}

function createBenchmarkTree() {
  const root = new BenchRoot({
    path: ["root"],
    type: "bench",
    sender: MockSender,
    instrumentation: alamos.NOOP,
    parent: null,
  });

  root._updateState({
    path: ["root"],
    type: "bench",
    state: {
      id: "root-1",
      value: 100,
      metadata: {
        timestamp: TimeStamp.now().milliseconds,
        tags: ["benchmark"],
        config: { setting1: "test", setting2: 42 },
      },
      status: "active",
    },
    create: shouldNotCallCreate,
  });

  // Create 15 L1 nodes, each with 15 L2 nodes, each with 15 L3 nodes
  for (let i = 0; i < 15; i++) {
    const l1Key = `l1-${i}`;
    root._updateState({
      path: ["root", l1Key],
      type: "bench",
      state: {
        id: l1Key,
        value: i * 10,
        metadata: {
          timestamp: TimeStamp.now().milliseconds,
          tags: ["l1", `group-${i}`],
          config: { index: i },
        },
        status: "active",
      },
      create: (parent) =>
        new BenchL1({
          path: ["root", l1Key],
          type: "bench",
          sender: MockSender,
          instrumentation: alamos.NOOP,
          parent,
        }),
    });

    for (let j = 0; j < 15; j++) {
      const l2Key = `l2-${i}-${j}`;
      root._updateState({
        path: ["root", l1Key, l2Key],
        type: "bench",
        state: {
          id: l2Key,
          value: j * 5,
          metadata: {
            timestamp: TimeStamp.now().milliseconds,
            tags: ["l2", `group-${i}-${j}`],
            config: { parentIndex: i, index: j },
          },
          status: "active",
        },
        create: (parent) =>
          new BenchL2({
            path: ["root", l1Key, l2Key],
            type: "bench",
            sender: MockSender,
            instrumentation: alamos.NOOP,
            parent,
          }),
      });

      for (let k = 0; k < 15; k++) {
        const l3Key = `l3-${i}-${j}-${k}`;
        root._updateState({
          path: ["root", l1Key, l2Key, l3Key],
          type: "bench",
          state: {
            id: l3Key,
            value: k,
            metadata: {
              timestamp: TimeStamp.now().milliseconds,
              tags: ["l3"],
              config: { parentL1: i, parentL2: j, index: k },
            },
            status: "pending",
          },
          create: (parent) =>
            new BenchL3({
              path: ["root", l1Key, l2Key, l3Key],
              type: "bench",
              sender: MockSender,
              instrumentation: alamos.NOOP,
              parent,
            }),
        });
      }
    }
  }
  return root;
}

const sparseState = (id: string, value: number) => ({
  id,
  value,
  metadata: { timestamp: TimeStamp.now().milliseconds, tags: [id], config: { value } },
  status: "active" as const,
});

function createSparseTree(): SparseRoot {
  const root = new SparseRoot({
    path: ["root"],
    type: "bench",
    sender: MockSender,
    instrumentation: alamos.NOOP,
    parent: null,
  });
  root._updateState({
    path: ["root"],
    type: "bench",
    state: sparseState("root", 100),
    create: shouldNotCallCreate,
  });
  for (let i = 0; i < 15; i++) {
    const l1Key = `l1-${i}`;
    root._updateState({
      path: ["root", l1Key],
      type: "bench",
      state: sparseState(l1Key, i),
      create: (parent) =>
        new SparseMid({
          path: ["root", l1Key],
          type: "bench",
          sender: MockSender,
          instrumentation: alamos.NOOP,
          parent,
        }),
    });
    for (let j = 0; j < 15; j++) {
      const l2Key = `l2-${i}-${j}`;
      root._updateState({
        path: ["root", l1Key, l2Key],
        type: "bench",
        state: sparseState(l2Key, j),
        create: (parent) =>
          new SparseMid({
            path: ["root", l1Key, l2Key],
            type: "bench",
            sender: MockSender,
            instrumentation: alamos.NOOP,
            parent,
          }),
      });
      for (let k = 0; k < 15; k++) {
        const l3Key = `l3-${i}-${j}-${k}`;
        root._updateState({
          path: ["root", l1Key, l2Key, l3Key],
          type: "bench",
          state: sparseState(l3Key, k),
          create: (parent) =>
            new SparseLeaf({
              path: ["root", l1Key, l2Key, l3Key],
              type: "bench",
              sender: MockSender,
              instrumentation: alamos.NOOP,
              parent,
            }),
        });
      }
    }
  }
  return root;
}

// Full-subscription worst case: every node reads its parent's value, so a root update
// touches all 3616 nodes either way. Guards against regression from the per-key
// bookkeeping overhead.
test("deep tree updates (full subscription)", async ({ bench }) => {
  let root: BenchRoot;
  await bench(
    "should update the entire tree",
    {
      beforeAll: () => {
        root = createBenchmarkTree();
      },
    },
    () => {
      root._updateState({
        path: ["root"],
        type: "bench",
        state: {
          id: "root-1",
          value: 200,
          metadata: {
            timestamp: TimeStamp.now().milliseconds,
            tags: ["benchmark", "updated"],
            config: { setting1: "test", setting2: 84 },
          },
          status: "active",
        },
        create: shouldNotCallCreate,
      });
    },
  ).run({ time: 1000 });
});

// Sparse-subscription case: same 3616-node tree, but only 225 leaves read the root's
// value. A root update re-runs only those subscribers, so this should be dramatically
// faster than the full-subscription case — the win the broadcast model could not get.
test("deep tree updates (sparse subscription)", async ({ bench }) => {
  let root: SparseRoot;
  await bench(
    "should update only the subscribed leaves",
    {
      beforeAll: () => {
        root = createSparseTree();
      },
    },
    () => {
      root._updateState({
        path: ["root"],
        type: "bench",
        state: sparseState("root", 200),
        create: shouldNotCallCreate,
      });
    },
  ).run({ time: 1000 });
});
