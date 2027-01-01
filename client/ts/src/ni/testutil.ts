// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, type destructor, id, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import type Synnax from "@/client";
import type { rack } from "@/rack";
import { createTestClient, waitForStreamLive } from "@/testutil";

interface NameOrder {
  field: "name";
  descending: boolean;
}

/** The part of an NI resource client that the list order specs use. */
interface Ordered {
  watch: (params: { where: { key: { in: string[] } }; order?: NameOrder }) => {
    onChange: (handler: () => void) => destructor.Destructor;
    retrieve: () => Promise<unknown>;
    getCached: () => { records: Array<{ key: string }> } | undefined;
  };
  create: (
    records: Array<{
      key: string;
      name: string;
      rack: rack.Key;
      resourceName: string;
      model: string;
    }>,
  ) => Promise<unknown>;
}

/** Tests the order in which a live list of the NI resource holds its records. */
export const describeListOrder = (resource: (client: Synnax) => Ordered): void => {
  describe("live list order", () => {
    const orderOf = async (
      order: NameOrder | undefined,
      records: Array<{ key: string; name: string }>,
    ): Promise<string[]> => {
      const client = createTestClient();
      await client.connect();
      await waitForStreamLive(client.connection);
      const prefix = id.create();
      const rack = await client.racks.create({ name: `where-order-${prefix}` });
      const list = resource(client).watch({
        where: { key: { in: records.map(({ key }) => key) } },
        order,
      });
      const close = list.onChange(() => {});
      try {
        await list.retrieve();
        await resource(client).create(
          records.map(({ key, name }) => ({
            key,
            name: `${prefix}${name}`,
            rack: rack.key,
            resourceName: "r",
            model: "m",
          })),
        );
        const held = () => list.getCached()?.records.map(({ key }) => key) ?? [];
        await expect.poll(() => held().length).toBe(records.length);
        return held();
      } finally {
        close();
      }
    };
    const keys = (): [string, string, string] => {
      const sorted = [uuid.create(), uuid.create(), uuid.create()].sort(compare.uuids);
      return [mustAt(sorted, 0), mustAt(sorted, 1), mustAt(sorted, 2)];
    };
    it("should order names by lower case, then by key", async () => {
      const [a, b, c] = keys();
      expect(
        await orderOf({ field: "name", descending: false }, [
          { key: c, name: "alpha" },
          { key: b, name: "Beta" },
          { key: a, name: "ALPHA" },
        ]),
      ).toEqual([a, c, b]);
    });

    it("should reverse the order and the key tie when descending", async () => {
      const [a, b, c] = keys();
      expect(
        await orderOf({ field: "name", descending: true }, [
          { key: a, name: "a" },
          { key: b, name: "A" },
          { key: c, name: "b" },
        ]),
      ).toEqual([c, b, a]);
    });

    it("should order by key alone with no order", async () => {
      const [a, b] = keys();
      expect(
        await orderOf(undefined, [
          { key: b, name: "a" },
          { key: a, name: "b" },
        ]),
      ).toEqual([a, b]);
    });
  });
};
