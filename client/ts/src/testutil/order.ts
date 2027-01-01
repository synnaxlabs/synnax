// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, uuid } from "@synnaxlabs/x";
import { mustAt, uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import type Synnax from "@/client";
import type { query } from "@/query";
import type { rack } from "@/rack";

interface Named {
  name: string;
}

interface NameOrdered<N> {
  create(records: N[]): Promise<unknown>;
  retrieve(params: { rack: number; order: { field: "name" } }): Promise<Named[]>;
  watch(params: { rack: number; order: NameOrder }): query.list.List<Named, unknown>;
}

/**
 * Describes the specs that order the records of a rack by name.
 * @param prefix - The prefix of the names of the racks and records that the specs
 * create.
 * @param createNew - Builds a new record with the name on the rack.
 * @param integrations - The integrations that the racks run.
 */
export const describeNameOrder = <N>(
  client: Synnax,
  records: NameOrdered<N>,
  {
    prefix,
    createNew,
    integrations = [],
  }: {
    prefix: string;
    createNew: (rack: number, name: string) => N;
    integrations?: rack.Integration[];
  },
): void => {
  describe("order", () => {
    const createNamed = async (rack: number, names: string[]) =>
      await records.create(names.map((name) => createNew(rack, name)));

    it("should retrieve records by name, ignoring case", async () => {
      const r = await client.racks.create({ name: `${prefix}-order`, integrations });
      const base = uniqueName(prefix);
      await createNamed(r.key, [`${base} beta`, `${base} Alpha`, `${base} gamma`]);
      const got = await records.retrieve({ rack: r.key, order: { field: "name" } });
      expect(got.map(({ name }) => name)).toEqual([
        `${base} Alpha`,
        `${base} beta`,
        `${base} gamma`,
      ]);
    });

    it("should place a created record in a watched list by name", async () => {
      const r = await client.racks.create({
        name: `${prefix}-order-watch`,
        integrations,
      });
      const base = uniqueName(prefix);
      await createNamed(r.key, [`${base} alpha`, `${base} Gamma`]);
      const list = records.watch({
        rack: r.key,
        order: { field: "name", descending: true },
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await createNamed(r.key, [`${base} Beta`]);
      await expect
        .poll(() => list.getCached()?.records.map(({ name }) => name))
        .toEqual([`${base} Gamma`, `${base} Beta`, `${base} alpha`]);
    });
  });
};

interface NameOrder {
  field: "name";
  descending: boolean;
}

interface Cursor {
  key: string;
  name?: string;
}

/** The cursor functions of a record type that {@link describeCompareCursors} specs. */
interface Cursors<R> {
  cursor: (record: R, order?: NameOrder) => Cursor;
  compareCursors: (a: Cursor, b: Cursor, order?: NameOrder) => number;
}

/**
 * Describes the specs of cursors that order records by name, ignoring case, and then by
 * key.
 * @param record - Builds a record with the key and the name.
 */
export const describeCompareCursors = <R>(
  { cursor, compareCursors }: Cursors<R>,
  record: (key: string, name: string) => R,
): void => {
  describe("compareCursors", () => {
    const keys = [uuid.create(), uuid.create()].sort(compare.uuids);
    const low = mustAt(keys, 0);
    const high = mustAt(keys, 1);

    it("should order names by lower case, then by key", () => {
      const order: NameOrder = { field: "name", descending: false };
      const positions = [
        record(high, "alpha"),
        record(low, "Beta"),
        record(low, "ALPHA"),
      ].map((r) => cursor(r, order));
      positions.sort((a, b) => compareCursors(a, b, order));
      expect(positions).toEqual([
        { key: low, name: "ALPHA" },
        { key: high, name: "alpha" },
        { key: low, name: "Beta" },
      ]);
    });

    it("should reverse the order and the key tie when descending", () => {
      const order: NameOrder = { field: "name", descending: true };
      const early = cursor(record(low, "a"), order);
      const tie = cursor(record(high, "a"), order);
      const late = cursor(record(low, "b"), order);
      expect([early, late, tie].sort((a, b) => compareCursors(a, b, order))).toEqual([
        late,
        tie,
        early,
      ]);
    });

    it("should return 0 for the same position", () => {
      const order: NameOrder = { field: "name", descending: false };
      const a = cursor(record(low, "a"), order);
      expect(compareCursors(a, { ...a }, order)).toBe(0);
    });

    it("should order by key alone with no order", () => {
      const positions = [record(high, "a"), record(low, "b")].map((r) => cursor(r));
      expect(positions).toEqual([{ key: high }, { key: low }]);
      expect(positions.sort((a, b) => compareCursors(a, b))).toEqual([
        { key: low },
        { key: high },
      ]);
    });

    it("should throw for a position with no name", () => {
      const order: NameOrder = { field: "name", descending: false };
      expect(() =>
        compareCursors({ key: low }, { key: high, name: "a" }, order),
      ).toThrow("a cursor has no name");
    });
  });
};
