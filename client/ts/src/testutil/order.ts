// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished } from "vitest";

import type Synnax from "@/client";
import type { query } from "@/query";

interface Named {
  name: string;
}

interface NameOrdered<N> {
  create(records: N[]): Promise<unknown>;
  retrieve(params: { rack: number; order: { field: "name" } }): Promise<Named[]>;
  watch(params: {
    rack: number;
    order: { field: "name"; descending: boolean };
  }): query.list.List<Named, unknown>;
}

/**
 * Describes the specs that order the records of a rack by name.
 * @param prefix - The prefix of the names of the racks that the specs create.
 * @param createNew - Builds a new record with the name on the rack.
 */
export const describeNameOrder = <N>(
  client: Synnax,
  records: NameOrdered<N>,
  {
    prefix,
    createNew,
  }: {
    prefix: string;
    createNew: (rack: number, name: string) => N;
  },
): void => {
  describe("order", () => {
    const createNamed = async (rack: number, names: string[]) =>
      await records.create(names.map((name) => createNew(rack, name)));

    it("should retrieve records by name, ignoring case", async () => {
      const r = await client.racks.create({ name: `${prefix}-order` });
      await createNamed(r.key, ["beta", "Alpha", "gamma"]);
      const got = await records.retrieve({ rack: r.key, order: { field: "name" } });
      expect(got.map(({ name }) => name)).toEqual(["Alpha", "beta", "gamma"]);
    });

    it("should place a created record in a watched list by name", async () => {
      const r = await client.racks.create({ name: `${prefix}-order-watch` });
      await createNamed(r.key, ["alpha", "Gamma"]);
      const list = records.watch({
        rack: r.key,
        order: { field: "name", descending: true },
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await createNamed(r.key, ["Beta"]);
      await expect
        .poll(() => list.getCached()?.records.map(({ name }) => name))
        .toEqual(["Gamma", "Beta", "alpha"]);
    });
  });
};
