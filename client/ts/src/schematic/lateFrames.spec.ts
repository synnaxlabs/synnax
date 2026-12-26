// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, test } from "vitest";

import { schematic } from "@/schematic";
import { createProxiedTestClient, createTestClient, expectLive } from "@/testutil";

const client = createTestClient();

const newProjectSchematic = async (c: ReturnType<typeof createTestClient>) => {
  const proj = await c.projects.create({ name: `late frames ${id.create()}` });
  const schem = await c.schematics.create({ project: proj.key, name: "late frames" });
  return { proj, schem };
};

const setNodes = (...keys: string[]): schematic.Action[] =>
  keys.map((key) =>
    schematic.setNode({
      node: {
        key,
        position: { x: 0, y: 0 },
        zIndex: 0,
        locked: false,
        config: schematic.nodeConfigZ.parse({ variant: "box" }),
      },
    }),
  );

const move = (key: string, x: number): schematic.Action =>
  schematic.setNodePosition({ key, position: { x, y: 0 } });

describe("Schematic", () => {
  describe("late frames", () => {
    const xOf = (
      c: ReturnType<typeof createTestClient>,
      key: schematic.Key,
      n: string,
    ): number | undefined =>
      expectLive(c.schematics.watch(key).getCached()).nodes.find((e) => e.key === n)
        ?.position.x;

    // Waits until c has applied every frame on the schematic that the Core sent before
    // the call, since a stream delivers frames in order.
    const caughtUp = async (
      c: ReturnType<typeof createTestClient>,
      key: schematic.Key,
    ): Promise<void> => {
      const sentinel = `sentinel-${id.create()}`;
      await client.schematics.dispatch(key, setNodes(sentinel));
      await expect.poll(() => xOf(c, key, sentinel), { timeout: 10_000 }).toBe(0);
    };

    // Returns a client whose change stream is live, and a schematic that the Core
    // creates once the proxy holds the stream. The client first caches the schematic
    // from a retrieve that reads the Core after the frames that the proxy holds.
    const heldClient = async () => {
      const { proxy, client: a } = await createProxiedTestClient();
      const { schem: other } = await newProjectSchematic(client);
      await a.schematics.retrieve(other.key);
      await caughtUp(a, other.key);
      const hold = proxy.holdStreams();
      const { schem } = await newProjectSchematic(client);
      return { hold, a, key: schem.key };
    };

    test("an undo takes back an edit whose echo arrives on a stream that opened during the send", async () => {
      const { schem } = await newProjectSchematic(client);
      await client.schematics.dispatch(schem.key, setNodes("n1"));
      const { proxy, client: a } = await createProxiedTestClient();
      const hold = proxy.holdStreams();
      // The retrieve opens the change stream, and the proxy holds the open ack of the
      // Core. The Core streams to a, and a does not know it yet.
      await a.schematics.retrieve(schem.key);
      await expect.poll(() => hold.held(), { timeout: 10_000 }).toBeGreaterThan(0);
      await a.schematics.dispatch(schem.key, [move("n1", 10)]);
      // The Core relays the echo of the move behind the open ack.
      await sleep.sleep(TimeSpan.milliseconds(200));
      hold.release();
      await caughtUp(a, schem.key);
      expect(xOf(a, schem.key, "n1")).toBe(10);
      expect(await a.schematics.undo(schem.key)).toBe(true);
    });

    test("an undo takes back an edit after a frame that the retrieve already holds", async () => {
      const { hold, a, key } = await heldClient();
      await client.schematics.dispatch(key, setNodes("n1", "n2"));
      await a.schematics.retrieve(key);
      expect(xOf(a, key, "n1")).toBe(0);
      await a.schematics.dispatch(key, [move("n1", 10)]);
      hold.release();
      await caughtUp(a, key);
      expect(xOf(a, key, "n1")).toBe(10);
      expect(await a.schematics.undo(key)).toBe(true);
    });

    test("frames that the retrieve already holds never show an older schematic", async () => {
      const { hold, a, key } = await heldClient();
      await client.schematics.dispatch(key, setNodes("n1"));
      await client.schematics.dispatch(key, [move("n1", 5)]);
      await a.schematics.retrieve(key);
      expect(xOf(a, key, "n1")).toBe(5);
      const shown: Array<number | undefined> = [];
      while (hold.held() > 0) {
        hold.releaseOne();
        await sleep.sleep(TimeSpan.milliseconds(5));
        shown.push(xOf(a, key, "n1"));
      }
      hold.release();
      await caughtUp(a, key);
      expect(xOf(a, key, "n1")).toBe(5);
      expect(shown.every((x) => x === 5)).toBe(true);
    }, 60_000);
  });
});
