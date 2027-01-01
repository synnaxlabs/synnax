// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient } from "@synnaxlabs/freighter";
import { binary, url, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, type Mock, vi } from "vitest";

import type { group } from "@/group";
import { schematic } from "@/schematic";
import { createStreamedCache, expectLive, testCoreAddress } from "@/testutil";

const createClient = (send: Mock): schematic.Client => {
  const { cache } = createStreamedCache();
  const unary = { send, use: vi.fn() };
  const endpoint = new url.URL(testCoreAddress());
  return new schematic.Client({
    unary,
    file: new HTTPClient({ endpoint, codec: binary.JSON_CODEC }),
    cache,
    groupStore: cache.createTable<group.Key, group.Group>({ name: "groups" }),
  });
};

describe("schematic.Client", () => {
  describe("undo", () => {
    it("should send one move of a node and one path of a line after three frames", async () => {
      const doc = schematic.schematicZ.parse({
        key: uuid.create(),
        name: "Test stand",
        nodes: ["a", "b"].map((key) => ({
          key,
          position: { x: 0, y: 0 },
          config: { variant: "box" },
        })),
        edges: [
          {
            key: "ab",
            source: { node: "a", param: "out" },
            target: { node: "b", param: "in" },
            config: { variant: "pipe", segments: [{ direction: "x", length: 9 }] },
          },
        ],
      });
      const send = vi
        .fn()
        .mockResolvedValueOnce({ schematics: [doc], seq: 1 })
        .mockResolvedValue({ actions: [] });
      const client = createClient(send);
      await client.retrieve(doc.key);
      const { config } = mustAt(doc.edges, 0);
      const frame = (x: number, length: number): schematic.Action[] => [
        schematic.setNodePosition({ key: "a", position: { x, y: 0 } }),
        ...schematic.setChanged({
          key: "ab",
          base: config,
          next: { ...config, segments: [{ direction: "x", length }] },
        }),
      ];
      for (const x of [1, 2, 3]) await client.dispatch(doc.key, frame(x, 9 - x));
      expect(await client.undo(doc.key)).toBe(true);
      const undone: schematic.Action[] = send.mock.lastCall?.[1].actions;
      expect(undone.map(({ type }) => type)).toEqual(["set", "set_node_position"]);
      expect(expectLive(client.watch(doc.key).getCached())).toEqual(doc);
    });
  });
});
