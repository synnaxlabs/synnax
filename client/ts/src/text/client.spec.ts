// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { lineplot } from "@/lineplot";
import { query } from "@/query";
import {
  createTestClient,
  expectDeleted,
  expectLive,
  expectUsesFetchOnlyOnMatch,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";
import { text } from "@/text";

const client = createTestClient();
const remote = createTestClient();

const createStyle = async (c = client): Promise<text.Style> =>
  await c.textStyles.create({ name: `style-${id.create()}`, size: 33, weight: 600 });

const createPlotUsing = async (
  c: typeof client,
  key: text.Key,
): Promise<lineplot.LinePlot> => {
  const project = await c.projects.create({ name: id.create() });
  return await c.linePlots.create({
    project: project.key,
    name: id.create(),
    title: { textStyle: { type: "named", key } },
  });
};

describe("text.Client", () => {
  describe("create", () => {
    it("should create a text style with a named color", async () => {
      const name = `Banner ${id.create()}`;
      const { key } = await client.colors.create({ name, light: "#ff0000" });
      const created = await client.textStyles.create({
        name,
        size: 33,
        weight: 600,
        color: { type: "named", key },
      });
      expect(created).toMatchObject({
        name,
        size: 33,
        weight: 600,
        color: { type: "named", key },
      });
      expect(await createTestClient().textStyles.retrieve(created.key)).toEqual(
        created,
      );
    });

    it("should create many text styles", async () => {
      const prefix = `many-${id.create()}`;
      const created = await client.textStyles.create([
        { name: `${prefix}-1`, size: 12, weight: 400 },
        { name: `${prefix}-2`, size: 16, weight: 600 },
      ]);
      expect(created.map((s) => s.name)).toEqual([`${prefix}-1`, `${prefix}-2`]);
    });

    it.each([
      ["a size below 8", { size: 7, weight: 400 }],
      ["a size above 120", { size: 121, weight: 400 }],
      ["a weight above 1000", { size: 14, weight: 1001 }],
    ])("should reject %s", async (_, look) => {
      await expect(
        client.textStyles.create({ name: id.create(), ...look }),
      ).rejects.toThrow("Failed to parse text style");
    });
  });

  describe("retrieve", () => {
    it("should retrieve a text style by its name", async () => {
      const created = await createStyle();
      expect(await createTestClient().textStyles.retrieve(created.name)).toEqual(
        created,
      );
    });

    it("should throw a NotFoundError for a key that no text style has", async () => {
      const key = uuid.create();
      await expect(client.textStyles.retrieve(key)).rejects.toThrow(
        new NotFoundError(`text style with key ${key} not found`),
      );
    });

    it("should retrieve a text style by its handle", async () => {
      const style = await client.textStyles.create({
        name: `Banner ${id.create()}`,
        size: 14,
        weight: 400,
      });
      expect(await client.textStyles.retrieve({ handle: style.handle })).toEqual([
        style,
      ]);
    });

    it("should retrieve text styles by search term", async () => {
      const prefix = `searchable-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.textStyles.create(
        names.map((name) => ({ name, size: 14, weight: 400 })),
      );
      const results = await client.textStyles.retrieve({ searchTerm: prefix });
      expect(results.map((s) => s.name).sort()).toEqual(names);
    });

    it("should retrieve the text styles of a project", async () => {
      const project = await client.projects.create({ name: id.create() });
      const inProject = await client.textStyles.create({
        name: id.create(),
        size: 14,
        weight: 400,
        project: project.key,
      });
      await createStyle();
      const retrieved = await remote.textStyles.retrieve({ projects: [project.key] });
      expect(retrieved.map((s) => s.key)).toEqual([inProject.key]);
    });
  });

  describe("dispatch", () => {
    it("should change the size and store it on the Core", async () => {
      const { key } = await createStyle();
      await client.textStyles.dispatch(key, text.set({ path: ["size"], value: 40 }));
      expect((await createTestClient().textStyles.retrieve(key)).size).toBe(40);
    });

    it("should set and remove the color", async () => {
      const { key } = await createStyle();
      await client.textStyles.dispatch(
        key,
        text.set({ path: ["color"], value: { type: "fixed", value: "#ff0000" } }),
      );
      expect((await createTestClient().textStyles.retrieve(key)).color?.type).toBe(
        "fixed",
      );
      await client.textStyles.dispatch(key, text.remove({ path: [], key: "color" }));
      expect((await createTestClient().textStyles.retrieve(key)).color).toBeUndefined();
    });

    it("should drop a size that the Core refuses", async () => {
      const { key } = await createStyle();
      await expect(
        client.textStyles.dispatch(key, text.set({ path: ["size"], value: 4 })),
      ).rejects.toThrow("size");
      expect(client.textStyles.store.get(key)?.size).toBe(33);
    });
  });

  describe("transactions", () => {
    it("should commit a size and a weight as one dispatch", async () => {
      const { key } = await createStyle();
      const tx = client.textStyles.beginTransaction(key);
      tx.add(text.set({ path: ["size"], value: 40 }));
      tx.add(text.set({ path: ["weight"], value: 250 }));
      await tx.commit();
      expect(await createTestClient().textStyles.retrieve(key)).toMatchObject({
        size: 40,
        weight: 250,
      });
    });
  });

  describe("delete", () => {
    it("should delete a text style by its key", async () => {
      const { key } = await createStyle();
      await client.textStyles.delete(key);
      await expect(createTestClient().textStyles.retrieve(key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should delete a text style in a batch", async () => {
      const { key } = await createStyle();
      await client.batch.send([client.textStyles.deleteRequest(key)]);
      await expect(createTestClient().textStyles.retrieve(key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should refuse to delete a built-in text style, and keep it", async () => {
      const { key, name } = mustAt(await client.textStyles.retrieveBuiltins(), 0);
      const err = await client.textStyles.delete(key).catch((e: unknown) => e);
      expect(err).toBeInstanceOf(ValidationError);
      expect(err).toMatchObject({
        message: expect.stringContaining(`cannot delete built-in text style ${name}`),
      });
      expect((await createTestClient().textStyles.retrieve(key)).key).toBe(key);
    });
  });

  describe("retrieveBuiltins", () => {
    it("should return the shipped values of the built-in text styles", async () => {
      const builtins = await client.textStyles.retrieveBuiltins();
      expect(builtins.map(({ name, size, weight }) => [name, size, weight])).toEqual([
        ["Title", 27, 600],
        ["Heading", 16, 600],
        ["Label", 14, 400],
        ["Readout", 16, 500],
        ["Note", 12, 400],
      ]);
    });

    it("should name text styles that the Core stores", async () => {
      const keys = (await client.textStyles.retrieveBuiltins()).map(({ key }) => key);
      const stored = await createTestClient().textStyles.retrieve(keys);
      expect(stored.map(({ key }) => key).sort()).toEqual([...keys].sort());
    });
  });

  describe("uses", () => {
    it("should retrieve empty uses for a text style that nothing uses", async () => {
      const created = await createStyle();
      const q = { key: created.key, includeUses: true };
      expect((await client.textStyles.retrieve(q)).uses).toEqual([]);
      expect((await client.textStyles.retrieve(created.key)).uses).toBeUndefined();
    });

    it("should update the uses of a text style as a line plot uses it", async () => {
      const c = createTestClient();
      await waitForStreamLive(c.connection);
      const created = await createStyle(c);
      const q = { key: created.key, includeUses: true };
      const off = c.textStyles.watch(q).onChange(() => {});
      try {
        expect((await c.textStyles.retrieve(q)).uses).toEqual([]);
        const plot = await createPlotUsing(c, created.key);
        await expect
          .poll(() => expectLive(c.textStyles.watch(q).getCached()).uses)
          .toEqual([lineplot.resourceID(plot.key)]);
        await c.linePlots.delete(plot.key);
        await expect
          .poll(() => expectLive(c.textStyles.watch(q).getCached()).uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it("should list the uses of a text style that a create adds to the list", async () => {
      const list = client.textStyles.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        await waitForStreamLive(client.connection);
        const { key } = await createStyle();
        await expect
          .poll(() => list.getCached()?.records.find((s) => s.key === key)?.uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it(
      "should fetch a list that reads uses again only for a foreign style it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const [prefix, otherName] = [id.create(), id.create()];
        const create = async (name: string) =>
          (await remote.textStyles.create({ name, size: 12, weight: 400 })).key;
        await expectUsesFetchOnlyOnMatch({
          route: "/text/style/retrieve",
          watchMatched: (c) =>
            c.textStyles.watch({ name: { startsWith: prefix }, includeUses: true }),
          watchForeign: (c) => c.textStyles.watch({ name: { eq: otherName } }),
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
      const created = await createStyle();
      expect(expectLive(client.textStyles.watch(created.key).getCached())).toEqual(
        created,
      );
    });

    it("should hold the corpse of a remote delete", async () => {
      const { key, name } = await createStyle();
      await waitForStreamLive(client.connection);
      await remote.textStyles.delete(key);
      await expect
        .poll(() => query.Deleted.matches(client.textStyles.watch(key).getCached()))
        .toBe(true);
      const cached = expectDeleted(client.textStyles.watch(key).getCached());
      expect(cached.corpse.name).toEqual(name);
    });

    it("should apply an edit that another client makes", async () => {
      const { key } = await createStyle();
      await client.textStyles.retrieve(key);
      await remote.textStyles.retrieve(key);
      await waitForStreamLive(client.connection);
      await remote.textStyles.dispatch(key, text.set({ path: ["size"], value: 40 }));
      await expect
        .poll(() => {
          const cached = client.textStyles.watch(key).getCached();
          return query.isLive(cached) ? cached.size : undefined;
        })
        .toBe(40);
    });
  });
});
