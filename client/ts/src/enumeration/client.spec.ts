// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as xcolor, id, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";

import type { color } from "@/color";
import { enumeration } from "@/enumeration";
import { icd } from "@/icd";
import { NotFoundError, PathError, ValidationError } from "@/index";
import { query } from "@/query";
import { schematic } from "@/schematic";
import {
  createTestClient,
  expectDeleted,
  expectLive,
  expectUsesFetchOnlyOnMatch,
  RECONCILE_RETRY,
  waitForCacheCurrent,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const remote = createTestClient();

const createEnumeration = async (c = client): Promise<enumeration.Enumeration> =>
  await c.enumerations.create({
    name: `enumeration-${id.create()}`,
    entries: [
      { key: "closed", value: 0, name: "Closed" },
      { key: "open", value: 1, name: "Open" },
    ],
  });

const createSchematicUsing = async (
  c: typeof client,
  key: enumeration.Key,
): Promise<schematic.Schematic> => {
  const project = await c.projects.create({ name: id.create() });
  return await c.schematics.create({
    project: project.key,
    name: id.create(),
    nodes: [
      {
        key: "select",
        position: { x: 0, y: 0 },
        zIndex: 0,
        config: schematic.nodeConfigZ.parse({ variant: "select", enumeration: key }),
      },
    ],
  });
};

const createICDUsing = async (
  c: typeof client,
  key: enumeration.Key,
): Promise<icd.ICD> =>
  await c.icds.create({
    name: id.create(),
    messages: [
      {
        name: "Status",
        payload: {
          format: "json",
          fields: [
            {
              type: "integer",
              name: "valve",
              pointer: "/valve",
              states: { enumeration: key, words: [] },
            },
          ],
        },
      },
    ],
  });

describe("enumeration.Client", () => {
  describe("create", () => {
    it("should create an enumeration with its entries", async () => {
      const created = await client.enumerations.create({
        name: `Breaker ${id.create()}`,
        entries: [
          { key: "open", value: 0, name: "Open" },
          {
            key: "tripped",
            value: 2,
            name: "Tripped",
            abnormal: true,
            color: { type: "fixed", value: "#ff0000" },
          },
        ],
      });
      expect(created.key).not.toHaveLength(0);
      expect(created.entries[1]).toEqual({
        key: "tripped",
        value: 2,
        name: "Tripped",
        abnormal: true,
        color: { type: "fixed", value: xcolor.construct("#ff0000") },
      });
      expect(await createTestClient().enumerations.retrieve(created.key)).toEqual(
        created,
      );
    });

    it("should create many enumerations", async () => {
      const prefix = `many-${id.create()}`;
      const created = await client.enumerations.create([
        { name: `${prefix}-1` },
        { name: `${prefix}-2` },
      ]);
      expect(created.map((e) => e.name)).toEqual([`${prefix}-1`, `${prefix}-2`]);
    });

    it("should reject two entries with one value", async () => {
      await expect(
        client.enumerations.create({
          name: `Breaker ${id.create()}`,
          entries: [
            { key: "a", value: 1, name: "A" },
            { key: "b", value: 1, name: "B" },
          ],
        }),
      ).rejects.toThrow("another entry has the value 1");
    });
  });

  describe("retrieve", () => {
    it("should retrieve an enumeration by its name", async () => {
      const created = await createEnumeration();
      expect(await createTestClient().enumerations.retrieve(created.name)).toEqual(
        created,
      );
    });

    it("should throw a NotFoundError for a key that no enumeration has", async () => {
      await expect(client.enumerations.retrieve(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should retrieve enumerations by where", async () => {
      const prefix = `where-${id.create()}`;
      const created = await client.enumerations.create([
        { name: `${prefix}-kept` },
        { name: `${prefix}-dropped` },
      ]);
      const kept = mustAt(created, 0);
      const dropped = mustAt(created, 1);
      const retrieved = await createTestClient().enumerations.retrieve({
        where: { name: { regex: `^${prefix}` }, not: { key: { eq: dropped.key } } },
      });
      expect(retrieved.map((e) => e.key)).toEqual([kept.key]);
    });

    it.each([
      ["without uses", false],
      ["with uses", true],
    ])(
      "should hold the seq of the read for a where query %s",
      async (_, includeUses) => {
        const created = await createEnumeration();
        const reader = createTestClient();
        // A read that starts before the stream opens holds no seq.
        await reader.connect();
        await waitForCacheCurrent(reader);
        const found = await reader.enumerations.retrieve({
          where: { name: { eq: created.name } },
          includeUses,
        });
        expect(found.map((e) => e.key)).toEqual([created.key]);
        expect(reader.enumerations.store.seqOf(created.key)).toBeGreaterThan(0);
      },
    );

    it("should retrieve enumerations by search term", async () => {
      const prefix = `searchable-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.enumerations.create(names.map((name) => ({ name })));
      const results = await client.enumerations.retrieve({ searchTerm: prefix });
      expect(results.map((e) => e.name).sort()).toEqual(names);
    });
  });

  describe("projects", () => {
    it("should retrieve the enumerations of a project", async () => {
      const project = await client.projects.create({ name: id.create() });
      const inProject = await client.enumerations.create({
        name: "Mode",
        project: project.key,
      });
      await createEnumeration();
      expect(inProject.project).toEqual(project.key);
      const retrieved = await remote.enumerations.retrieve({ projects: [project.key] });
      expect(retrieved.map((e) => e.key)).toEqual([inProject.key]);
    });

    it("should move a cached enumeration into a project", async () => {
      const project = await client.projects.create({ name: id.create() });
      const { key } = await createEnumeration();
      await client.enumerations.dispatch(
        key,
        enumeration.set({ path: ["project"], value: project.key }),
      );
      expect((await client.enumerations.retrieve(key)).project).toEqual(project.key);
    });
  });

  describe("dispatch", () => {
    it("should insert an entry and store it on the Core", async () => {
      const created = await createEnumeration();
      await client.enumerations.retrieve(created.key);
      expect(
        await client.enumerations.dispatch(
          created.key,
          enumeration.insert({
            path: ["entries"],
            value: { key: "fault", value: 2, name: "Fault", abnormal: true },
            after: "open",
          }),
        ),
      ).toBe(true);
      const stored = await createTestClient().enumerations.retrieve(created.key);
      expect(stored.entries.map((e) => e.name)).toEqual(["Closed", "Open", "Fault"]);
    });

    it("should store a named color on an entry", async () => {
      const named = await client.colors.create({
        name: `color-${id.create()}`,
        light: "#00ff00",
      });
      const created = await createEnumeration();
      await client.enumerations.retrieve(created.key);
      const ref: color.Ref = { type: "named", key: named.key };
      await client.enumerations.dispatch(
        created.key,
        enumeration.set({ path: ["entries", "open", "color"], value: ref }),
      );
      const stored = await createTestClient().enumerations.retrieve(created.key);
      expect(mustAt(stored.entries, 1).color).toEqual(ref);
    });
  });

  describe("rename", () => {
    it("should rename an enumeration that the client never read", async () => {
      const { key, entries } = await createEnumeration();
      const renamed = `Renamed ${id.create()}`;
      await createTestClient().enumerations.rename(key, renamed);
      const stored = await createTestClient().enumerations.retrieve(key);
      expect(stored.name).toEqual(renamed);
      expect(stored.entries).toEqual(entries);
    });
  });

  describe("batch", () => {
    it("should create an enumeration and an ICD in one transaction", async () => {
      const name = `batched-${id.create()}`;
      const create = client.enumerations.createRequest({
        name,
        entries: [{ key: "open", value: 1, name: "Open" }],
      });
      const { key } = mustAt(create.payload.enumerations, 0);
      const icdName = `Valves ${id.create()}`;
      const icdCreate = client.icds.createRequest({ name: icdName, messages: [] });
      const { key: icdKey } = mustAt(icdCreate.payload.icds, 0);
      await client.batch.send([create, icdCreate]);
      for (const c of [client, createTestClient()]) {
        expect((await c.enumerations.retrieve(key)).name).toEqual(name);
        expect((await c.icds.retrieve(icdKey)).name).toEqual(icdName);
      }
    });

    it("should number a taken name with renameIfTaken", async () => {
      const { name } = await createEnumeration();
      const create = client.enumerations.createRequest(
        { name, entries: [] },
        { renameIfTaken: true },
      );
      const { key } = mustAt(create.payload.enumerations, 0);
      await client.batch.send([create]);
      for (const c of [client, createTestClient()])
        expect((await c.enumerations.retrieve(key)).name).toBe(`${name} (1)`);
    });

    it("should create no enumeration when a later request fails", async () => {
      const refused = await client.icds.create({
        name: `Refused ${id.create()}`,
        messages: [],
      });
      const create = client.enumerations.createRequest({ name: "Discarded" });
      const { key } = mustAt(create.payload.enumerations, 0);
      const err = await client.batch
        .send([
          create,
          client.icds.dispatchRequest(
            refused.key,
            icd.set({ path: ["key"], value: uuid.create() }),
          ),
        ])
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(PathError);
      expect(err).toMatchObject({
        path: ["requests", "1"],
        error: expect.any(ValidationError),
        message: expect.stringMatching(/^\[key\]: the path names no editable field/),
      });
      for (const c of [client, createTestClient()])
        await expect(c.enumerations.retrieve(key)).rejects.toThrow(
          new NotFoundError(`enumeration with key ${key} not found`),
        );
    });

    it("should list an enumeration in a query for uses before its batch commits", async () => {
      const list = client.enumerations.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        const create = client.enumerations.createRequest({
          name: id.create(),
          entries: [],
        });
        const { key } = mustAt(create.payload.enumerations, 0);
        await client.batch.send([create], {
          onOptimistic: async () =>
            await expect
              .poll(() => list.getCached()?.records.find((e) => e.key === key)?.uses)
              .toEqual([]),
        });
      } finally {
        off();
      }
    });
  });

  describe("delete", () => {
    it("should delete an enumeration by its key", async () => {
      const created = await createEnumeration();
      await client.enumerations.delete(created.key);
      await expect(
        createTestClient().enumerations.retrieve(created.key),
      ).rejects.toThrow(NotFoundError);
    });

    it("should refuse to delete a built-in enumeration", async () => {
      const valve = mustAt(await client.enumerations.retrieveBuiltins(), 0);
      await expect(client.enumerations.delete(valve.key)).rejects.toThrow(
        "cannot delete built-in enumeration Valve",
      );
    });

    it("should delete an enumeration in a batch", async () => {
      const created = await createEnumeration();
      await client.batch.send([client.enumerations.deleteRequest(created.key)]);
      await expect(
        createTestClient().enumerations.retrieve(created.key),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("replace", () => {
    it("should delete the replaced enumeration and keep the other", async () => {
      const [from, to] = await Promise.all([createEnumeration(), createEnumeration()]);
      await client.enumerations.replace(from.key, to.key);
      const other = createTestClient();
      await expect(other.enumerations.retrieve(from.key)).rejects.toThrow(
        NotFoundError,
      );
      expect((await other.enumerations.retrieve(to.key)).name).toEqual(to.name);
    });

    it("should refuse to replace a built-in enumeration", async () => {
      const valve = mustAt(await client.enumerations.retrieveBuiltins(), 0);
      const to = await createEnumeration();
      await expect(client.enumerations.replace(valve.key, to.key)).rejects.toThrow(
        "cannot delete built-in enumeration Valve",
      );
    });
  });

  describe("retrieveBuiltins", () => {
    it("should return the shipped values of the built-in enumerations", async () => {
      const builtins = await client.enumerations.retrieveBuiltins();
      expect(builtins.map((e) => e.name)).toEqual([
        "Valve",
        "Normally open valve",
        "Pump",
        "Switch",
        "Light",
        "Line contents",
      ]);
      expect(mustAt(builtins, 0).entries.map((e) => [e.value, e.name])).toEqual([
        [0, "Closed"],
        [1, "Open"],
      ]);
    });
  });

  describe("uses", () => {
    it("should retrieve empty uses for an enumeration that nothing uses", async () => {
      const created = await createEnumeration();
      const q = { key: created.key, includeUses: true };
      expect((await client.enumerations.retrieve(q)).uses).toEqual([]);
      expect((await client.enumerations.retrieve(created.key)).uses).toBeUndefined();
    });

    it("should update the uses of an enumeration as a schematic uses it", async () => {
      const c = createTestClient();
      await waitForStreamLive(c.connection);
      const created = await createEnumeration(c);
      const q = { key: created.key, includeUses: true };
      const off = c.enumerations.watch(q).onChange(() => {});
      try {
        expect((await c.enumerations.retrieve(q)).uses).toEqual([]);
        const s = await createSchematicUsing(c, created.key);
        await expect
          .poll(() => expectLive(c.enumerations.watch(q).getCached()).uses)
          .toEqual([schematic.resourceID(s.key)]);
        await c.schematics.delete(s.key);
        await expect
          .poll(() => expectLive(c.enumerations.watch(q).getCached()).uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it("should update the uses of an enumeration as an ICD links it", async () => {
      const c = createTestClient();
      await waitForStreamLive(c.connection);
      const created = await createEnumeration(c);
      const q = { key: created.key, includeUses: true };
      const off = c.enumerations.watch(q).onChange(() => {});
      try {
        expect((await c.enumerations.retrieve(q)).uses).toEqual([]);
        const ic = await createICDUsing(c, created.key);
        await expect
          .poll(() => expectLive(c.enumerations.watch(q).getCached()).uses)
          .toEqual([icd.resourceID(ic.key)]);
        await c.icds.delete(ic.key);
        await expect
          .poll(() => expectLive(c.enumerations.watch(q).getCached()).uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it("should list an enumeration that a slow create adds to a query for uses", async () => {
      const list = client.enumerations.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        await waitForStreamLive(client.connection);
        const key = uuid.create();
        await client.enumerations.create(
          { key, name: id.create(), entries: [] },
          // A commit slower than the list's refetch lets the refetch miss the key.
          { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(300)) },
        );
        await expect
          .poll(() => list.getCached()?.records.find((e) => e.key === key)?.uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it(
      "should fetch a list that reads uses again only for a foreign enumeration it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const [prefix, otherName] = [id.create(), id.create()];
        const create = async (name: string) =>
          (await remote.enumerations.create({ name, entries: [] })).key;
        await expectUsesFetchOnlyOnMatch({
          route: "/enumeration/retrieve",
          watchMatched: (c) =>
            c.enumerations.watch({ name: { startsWith: prefix }, includeUses: true }),
          watchForeign: (c) => c.enumerations.watch({ name: { eq: otherName } }),
          createMatched: async () => await create(`${prefix}-0`),
          createForeign: async () => await create(otherName),
        });
      },
    );

    it("should keep the uses of an enumeration when a create of its key fails", async () => {
      const created = await createEnumeration();
      const s = await createSchematicUsing(client, created.key);
      const q = { key: created.key, includeUses: true };
      const off = client.enumerations.watch(q).onChange(() => {});
      try {
        const uses = [schematic.resourceID(s.key)];
        expect((await client.enumerations.retrieve(q)).uses).toEqual(uses);
        await expect(
          client.enumerations.create({
            key: created.key,
            name: id.create(),
            entries: [],
          }),
        ).rejects.toThrow(created.key);
        expect(expectLive(client.enumerations.watch(q).getCached()).uses).toEqual(uses);
      } finally {
        off();
      }
    });
  });

  describe("store", () => {
    beforeAll(async () => {
      await client.connect();
      await remote.connect();
    });

    it("should serve a key query from the record that create writes", async () => {
      const created = await createEnumeration();
      expect(expectLive(client.enumerations.watch(created.key).getCached())).toEqual(
        created,
      );
    });

    it("should hold the corpse of a remote delete", async () => {
      const created = await createEnumeration();
      await waitForStreamLive(client.connection);
      await remote.enumerations.delete(created.key);
      await expect
        .poll(() =>
          query.Deleted.matches(client.enumerations.watch(created.key).getCached()),
        )
        .toBe(true);
      const cached = expectDeleted(client.enumerations.watch(created.key).getCached());
      expect(cached.corpse.name).toEqual(created.name);
    });

    it("should apply an entry edit that another client makes", async () => {
      const created = await createEnumeration();
      await client.enumerations.retrieve(created.key);
      await remote.enumerations.retrieve(created.key);
      await waitForStreamLive(client.connection);
      await remote.enumerations.dispatch(
        created.key,
        enumeration.set({ path: ["entries", "open", "name"], value: "Opened" }),
      );
      await expect
        .poll(() => {
          const cached = client.enumerations.watch(created.key).getCached();
          return query.isLive(cached) ? mustAt(cached.entries, 1).name : undefined;
        })
        .toBe("Opened");
    });

    it("should inline a deleted named color into the cached entry", async () => {
      const named = await client.colors.create({
        name: `color-${id.create()}`,
        light: "#00ff00",
      });
      const created = await client.enumerations.create({
        name: `enumeration-${id.create()}`,
        entries: [
          { key: "on", value: 1, name: "On", color: { type: "named", key: named.key } },
        ],
      });
      await waitForStreamLive(client.connection);
      await remote.colors.delete(named.key);
      await expect
        .poll(() => {
          const cached = client.enumerations.watch(created.key).getCached();
          return query.isLive(cached) ? mustAt(cached.entries, 0).color : undefined;
        })
        .toEqual({ type: "fixed", value: xcolor.construct("#00ff00") });
    });
  });
});
