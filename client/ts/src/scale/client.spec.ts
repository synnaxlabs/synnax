// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";

import { icd } from "@/icd";
import { NotFoundError, PathError, ValidationError } from "@/index";
import { query } from "@/query";
import { scale } from "@/scale";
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

const PRESSURE: scale.New["curve"] = {
  type: "map",
  raw: { lower: 0.5, upper: 4.5 },
  scaled: { lower: 0, upper: 500 },
};

const createScale = async (c = client): Promise<scale.Scale> =>
  await c.scales.create({ name: `scale-${id.create()}`, curve: PRESSURE });

describe("scale.Client", () => {
  describe("create", () => {
    it("should create a scale with the facts from a calibration sheet", async () => {
      const calibrated = new TimeStamp("2026-03-03T00:00:00Z");
      const due = calibrated.add(TimeSpan.days(365));
      const created = await client.scales.create({
        name: `PT-104 ${id.create()}`,
        rawUnit: "V",
        scaledUnit: "psi",
        curve: PRESSURE,
        serialNumber: "88213",
        calibrated,
        due,
      });
      expect(created).toMatchObject({
        rawUnit: "V",
        scaledUnit: "psi",
        curve: PRESSURE,
        serialNumber: "88213",
        calibrated,
        due,
      });
      expect(await createTestClient().scales.retrieve(created.key)).toEqual(created);
    });

    it("should reject a due date that is not midnight UTC", async () => {
      await expect(
        client.scales.create({
          name: `scale-${id.create()}`,
          curve: PRESSURE,
          due: new TimeStamp("2027-03-03T18:30:00Z"),
        }),
      ).rejects.toThrow("must be midnight UTC of a day");
    });

    it("should reject a table whose readings do not increase", async () => {
      await expect(
        client.scales.create({
          name: id.create(),
          curve: {
            type: "table",
            breakpoints: [
              { raw: 1, scaled: 0 },
              { raw: 1, scaled: 1 },
            ],
          },
        }),
      ).rejects.toThrow("must be greater than the item before it");
    });

    it("should create many scales", async () => {
      const prefix = `many-${id.create()}`;
      const created = await client.scales.create([
        { name: `${prefix}-1`, curve: PRESSURE },
        { name: `${prefix}-2`, curve: PRESSURE },
      ]);
      expect(created.map((s) => s.name)).toEqual([`${prefix}-1`, `${prefix}-2`]);
    });
  });

  describe("retrieve", () => {
    it("should retrieve a scale by its name", async () => {
      const created = await createScale();
      expect(await createTestClient().scales.retrieve(created.name)).toEqual(created);
    });

    it("should throw a NotFoundError for a key that no scale has", async () => {
      await expect(client.scales.retrieve(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should retrieve scales by where", async () => {
      const prefix = `where-${id.create()}`;
      const created = await client.scales.create([
        { name: `${prefix}-kept`, curve: PRESSURE },
        { name: `${prefix}-dropped`, curve: PRESSURE },
      ]);
      const kept = mustAt(created, 0);
      const dropped = mustAt(created, 1);
      const retrieved = await createTestClient().scales.retrieve({
        where: { name: { regex: `^${prefix}` }, not: { key: { eq: dropped.key } } },
      });
      expect(retrieved.map((s) => s.key)).toEqual([kept.key]);
    });

    it.each([
      ["without uses", false],
      ["with uses", true],
    ])(
      "should hold the seq of the read for a where query %s",
      async (_, includeUses) => {
        const created = await createScale();
        const reader = createTestClient();
        // A read that starts before the stream opens holds no seq.
        await reader.connect();
        await waitForCacheCurrent(reader);
        const found = await reader.scales.retrieve({
          where: { name: { eq: created.name } },
          includeUses,
        });
        expect(found.map((s) => s.key)).toEqual([created.key]);
        expect(reader.scales.store.seqOf(created.key)).toBeGreaterThan(0);
      },
    );

    it("should find a scale by the serial number of its sensor", async () => {
      const serialNumber = id.create();
      const { key } = await client.scales.create({
        name: `scale-${id.create()}`,
        curve: PRESSURE,
        serialNumber,
      });
      const results = await client.scales.retrieve({ searchTerm: serialNumber });
      expect(results.map((s) => s.key)).toEqual([key]);
    });

    it("should retrieve scales by search term", async () => {
      const prefix = `searchable-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.scales.create(names.map((name) => ({ name, curve: PRESSURE })));
      const results = await client.scales.retrieve({ searchTerm: prefix });
      expect(results.map((s) => s.name).sort()).toEqual(names);
    });
  });

  describe("projects", () => {
    it("should retrieve the scales of a project", async () => {
      const project = await client.projects.create({ name: id.create() });
      const inProject = await client.scales.create({
        name: `scale-${id.create()}`,
        curve: PRESSURE,
        project: project.key,
      });
      await createScale();
      expect(inProject.project).toEqual(project.key);
      const retrieved = await remote.scales.retrieve({ projects: [project.key] });
      expect(retrieved.map((s) => s.key)).toEqual([inProject.key]);
    });

    it("should move a cached scale into a project", async () => {
      const project = await client.projects.create({ name: id.create() });
      const { key } = await createScale();
      await client.scales.dispatch(
        key,
        scale.set({ path: ["project"], value: project.key }),
      );
      expect((await client.scales.retrieve(key)).project).toEqual(project.key);
    });
  });

  describe("dispatch", () => {
    it("should change the curve and store it on the Core", async () => {
      const { key } = await createScale();
      await client.scales.retrieve(key);
      const curve = { type: "polynomial", coeffs: [1, 2, 3] };
      expect(
        await client.scales.dispatch(key, scale.set({ path: ["curve"], value: curve })),
      ).toBe(true);
      expect((await createTestClient().scales.retrieve(key)).curve).toEqual(curve);
    });

    it("should set and clear the due date", async () => {
      const { key } = await createScale();
      await client.scales.retrieve(key);
      const due = new TimeStamp("2027-03-03T00:00:00Z");
      await client.scales.dispatch(key, scale.set({ path: ["due"], value: due }));
      expect((await createTestClient().scales.retrieve(key)).due).toEqual(due);
      await client.scales.dispatch(key, scale.remove({ path: [], key: "due" }));
      expect((await createTestClient().scales.retrieve(key)).due).toBeUndefined();
    });
  });

  describe("rename", () => {
    it("should rename a scale that the client never read", async () => {
      const { key } = await createScale();
      const renamed = `Renamed ${id.create()}`;
      await createTestClient().scales.rename(key, renamed);
      const stored = await createTestClient().scales.retrieve(key);
      expect(stored.name).toEqual(renamed);
      expect(stored.curve).toEqual(PRESSURE);
    });
  });

  describe("batch", () => {
    it("should create a scale and an ICD in one transaction", async () => {
      const name = `batched-${id.create()}`;
      const create = client.scales.createRequest({
        name,
        curve: PRESSURE,
      });
      const { key } = mustAt(create.payload.scales, 0);
      const icdName = `Valves ${id.create()}`;
      const icdCreate = client.icds.createRequest({ name: icdName, messages: [] });
      const { key: icdKey } = mustAt(icdCreate.payload.icds, 0);
      await client.batch.send([create, icdCreate]);
      for (const c of [client, createTestClient()]) {
        expect((await c.scales.retrieve(key)).name).toEqual(name);
        expect((await c.icds.retrieve(icdKey)).name).toEqual(icdName);
      }
    });

    it("should number a taken name with renameIfTaken", async () => {
      const { name } = await createScale();
      const create = client.scales.createRequest(
        { name, curve: PRESSURE },
        { renameIfTaken: true },
      );
      const { key } = mustAt(create.payload.scales, 0);
      await client.batch.send([create]);
      for (const c of [client, createTestClient()])
        expect((await c.scales.retrieve(key)).name).toBe(`${name} (1)`);
    });

    it("should create no scale when a later request fails", async () => {
      const refused = await client.icds.create({
        name: `Refused ${id.create()}`,
        messages: [],
      });
      const create = client.scales.createRequest({
        name: "Discarded",
        curve: PRESSURE,
      });
      const { key } = mustAt(create.payload.scales, 0);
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
        await expect(c.scales.retrieve(key)).rejects.toThrow(
          new NotFoundError(`scale with key ${key} not found`),
        );
    });

    it("should list a scale in a query for uses before its batch commits", async () => {
      const list = client.scales.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        const create = client.scales.createRequest({
          name: id.create(),
          curve: PRESSURE,
        });
        const { key } = mustAt(create.payload.scales, 0);
        await client.batch.send([create], {
          onOptimistic: async () =>
            await expect
              .poll(() => list.getCached()?.records.find((s) => s.key === key)?.uses)
              .toEqual([]),
        });
      } finally {
        off();
      }
    });
  });

  describe("delete", () => {
    it("should delete a scale by its key", async () => {
      const created = await createScale();
      await client.scales.delete(created.key);
      await expect(createTestClient().scales.retrieve(created.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should delete a scale in a batch", async () => {
      const created = await createScale();
      await client.batch.send([client.scales.deleteRequest(created.key)]);
      await expect(createTestClient().scales.retrieve(created.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("uses", () => {
    it("should retrieve empty uses for a scale that nothing uses", async () => {
      const created = await createScale();
      const q = { key: created.key, includeUses: true };
      expect((await client.scales.retrieve(q)).uses).toEqual([]);
      expect((await client.scales.retrieve(created.key)).uses).toBeUndefined();
    });

    it("should list a scale that a slow create adds to a query for uses", async () => {
      const list = client.scales.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        await waitForStreamLive(client.connection);
        const key = uuid.create();
        await client.scales.create(
          { key, name: id.create(), curve: PRESSURE },
          // A commit slower than the list's refetch lets the refetch miss the key.
          { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(300)) },
        );
        await expect
          .poll(() => list.getCached()?.records.find((s) => s.key === key)?.uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it(
      "should fetch a list that reads uses again only for a foreign scale it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const [prefix, otherName] = [id.create(), id.create()];
        const create = async (name: string) =>
          (await remote.scales.create({ name, curve: PRESSURE })).key;
        await expectUsesFetchOnlyOnMatch({
          route: "/scale/retrieve",
          watchMatched: (c) =>
            c.scales.watch({ name: { startsWith: prefix }, includeUses: true }),
          watchForeign: (c) => c.scales.watch({ name: { eq: otherName } }),
          createMatched: async () => await create(`${prefix}-0`),
          createForeign: async () => await create(otherName),
        });
      },
    );
  });

  describe("store", () => {
    beforeAll(async () => {
      await client.connect();
      await remote.connect();
    });

    it("should serve a key query from the record that create writes", async () => {
      const created = await createScale();
      expect(expectLive(client.scales.watch(created.key).getCached())).toEqual(created);
    });

    it("should hold the corpse of a remote delete", async () => {
      const created = await createScale();
      await waitForStreamLive(client.connection);
      await remote.scales.delete(created.key);
      await expect
        .poll(() => query.Deleted.matches(client.scales.watch(created.key).getCached()))
        .toBe(true);
      const cached = expectDeleted(client.scales.watch(created.key).getCached());
      expect(cached.corpse.name).toEqual(created.name);
    });

    it("should apply an edit that another client makes", async () => {
      const created = await createScale();
      await client.scales.retrieve(created.key);
      await remote.scales.retrieve(created.key);
      await waitForStreamLive(client.connection);
      await remote.scales.dispatch(
        created.key,
        scale.set({ path: ["serialNumber"], value: "90001" }),
      );
      await expect
        .poll(() => {
          const cached = client.scales.watch(created.key).getCached();
          return query.isLive(cached) ? cached.serialNumber : undefined;
        })
        .toBe("90001");
    });
  });
});
