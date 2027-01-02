// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  defaultConnector,
  HTTPClient,
  REQUEST_SIZE_LIMIT,
  RequestTooLarge,
} from "@synnaxlabs/freighter";
import {
  binary,
  id,
  runtime,
  sleep,
  TimeSpan,
  TimeStamp,
  url,
  uuid,
} from "@synnaxlabs/x";
import { describe, expect, test } from "vitest";

import { NotFoundError, TooLargeError, ValidationError } from "@/index";
import { log } from "@/log";
import { panel } from "@/panel";
import { project } from "@/project";
import { query } from "@/query";
import { ranger } from "@/ranger";
import { createTestClient, waitForStreamLive } from "@/testutil";

const client = createTestClient();

describe("Project", () => {
  describe("create", () => {
    test("create one", async () => {
      const name = `Schematic ${id.create()}`;
      const proj = await client.projects.create({
        name,
      });
      expect(proj.name).toEqual(name);
      expect(proj.key).not.toEqual(uuid.ZERO);
    });
    test("rename sent right after the create goes after it", async () => {
      const newName = `Right after ${id.create()}`;
      const name = `Schematic ${id.create()}`;
      const key = uuid.create();
      const created = client.projects.create(
        { key, name },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.projects.rename(key, newName);
      await created;
      await renamed;
      const res = await client.projects.retrieve(key);
      expect(res.name).toEqual(newName);
    });
  });
  describe("lookUpKey", () => {
    test("should return the key of a project by its name", async () => {
      const proj = await client.projects.create({ name: `Lookup ${id.create()}` });
      expect(await client.projects.lookUpKey(proj.name)).toEqual(proj.key);
    });
    test("should return the key of the project", async () => {
      const proj = await client.projects.create({ name: `Lookup ${id.create()}` });
      expect(await client.projects.lookUpKey(proj)).toEqual(proj.key);
    });
    test("should refuse a project with no key", async () => {
      const proj = await client.projects.create({ name: `Lookup ${id.create()}` });
      // @ts-expect-error - a project with no key does not name a project.
      await expect(client.projects.lookUpKey({ name: proj.name })).rejects.toThrow(
        ValidationError,
      );
    });
  });
  describe("rename", () => {
    test("rename one", async () => {
      const renamed = `Schematic2 ${id.create()}`;
      const name = `Schematic ${id.create()}`;
      const proj = await client.projects.create({
        name,
      });
      await client.projects.rename(proj.key, renamed);
      const res = await client.projects.retrieve(proj.key);
      expect(res.name).toEqual(renamed);
    });
  });
  describe("dispatch", () => {
    test("should apply the action to the project", async () => {
      const proj = await client.projects.create({ name: `Schematic ${id.create()}` });
      const name = `project-${id.create()}`;
      await client.projects.dispatch(
        proj.key,
        project.set({ path: ["name"], value: name }),
      );
      expect((await createTestClient().projects.retrieve(proj.key)).name).toEqual(name);
    });
  });
  describe("delete", () => {
    test("delete one", async () => {
      const name = `Schematic ${id.create()}`;
      const proj = await client.projects.create({
        name,
      });
      await client.projects.delete(proj.key);
      await expect(client.projects.retrieve(proj.key)).rejects.toThrow(
        new NotFoundError(`project with key ${proj.key} not found`),
      );
    });
  });
  describe("retrieve", () => {
    test("read a string in the format of a key as a key, and any other as a name", async () => {
      const proj = await client.projects.create({ name: `Stand ${id.create()}` });
      expect(await client.projects.retrieve(proj.key)).toEqual(proj);
      expect(await client.projects.retrieve(proj.name)).toEqual(proj);
    });
    test("throw a NotFoundError for a name that no project has", async () => {
      const name = `Stand ${id.create()}`;
      await expect(client.projects.retrieve(name)).rejects.toThrow(NotFoundError);
    });
    test("retrieve projects by search term", async () => {
      const prefix = `searchable-project-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await client.projects.create(names.map((name) => ({ name })));
      const results = await client.projects.retrieve({ searchTerm: prefix });
      expect(results.map((p) => p.name).sort()).toEqual(names);
    });
    test("throw a NotFoundError for a missing key in a key list", async () => {
      const proj = await client.projects.create({ name: `survivor ${id.create()}` });
      const missing = uuid.create();
      await expect(client.projects.retrieve([proj.key, missing])).rejects.toThrow(
        new NotFoundError(`project with key ${missing} not found`),
      );
    });
    test("omit missing keys from a filter on keys", async () => {
      const proj = await client.projects.create({ name: `survivor ${id.create()}` });
      const res = await client.projects.retrieve({ key: [proj.key, uuid.create()] });
      expect(res.map(({ key }) => key)).toEqual([proj.key]);
    });
  });
  describe("export", () => {
    // Zip entry names are stored uncompressed, so the raw archive names the bundle's
    // files without the spec needing a zip reader.
    const download = async (key: string): Promise<string> => {
      const { stream } = await client.projects.export(key, { encoding: "JSON" });
      return new TextDecoder().decode(await new Response(stream).arrayBuffer());
    };

    test("exports each record to the folder of its type", async () => {
      const proj = await client.projects.create({ name: `export-${id.create()}` });
      const l = await client.logs.create({ project: proj.key, name: "Metrics Log" });
      await client.panels.create({
        key: uuid.create(),
        name: "Controls",
        project: proj.key,
        root: {
          variant: "leaf",
          tabs: [
            {
              key: uuid.create(),
              variant: "resource",
              resource: log.resourceID(l.key),
            },
          ],
        },
      });
      const archive = await download(proj.key);
      expect(archive.startsWith("PK")).toBe(true);
      expect(archive).toContain("synnax.json");
      expect(archive).toContain("/project.json");
      expect(archive).toContain("/logs/metrics log.json");
      expect(archive).toContain("/panels/controls.json");
    });

    test("grouped members export into directories", async () => {
      const proj = await client.projects.create({ name: `export-${id.create()}` });
      const g = await client.groups.create({
        parent: project.resourceID(proj.key),
        name: "Propulsion",
      });
      const l = await client.logs.create({ project: proj.key, name: "Pressure" });
      await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
      const archive = await download(proj.key);
      expect(archive).toContain("/logs/propulsion/pressure.json");
    });

    test("suffixes the second of two records that take one filename", async () => {
      const proj = await client.projects.create({ name: `export-${id.create()}` });
      await client.logs.create({ project: proj.key, name: "Pressure" });
      await client.logs.create({ project: proj.key, name: "pressure" });
      const archive = await download(proj.key);
      expect(archive).toContain("/logs/pressure.json");
      expect(archive).toContain("/logs/pressure (1).json");
    });

    describe("with a Core that is not real", () => {
      /** Exports a project from a Core that sends files after a wait. */
      const exportFiles = async (
        files: Record<string, string>,
        wait: TimeSpan = TimeSpan.ZERO,
      ): Promise<string> => {
        const http = new HTTPClient({
          endpoint: new url.URL({ host: "localhost", port: 1 }),
          codec: binary.JSON_CODEC,
          timeout: TimeSpan.milliseconds(1),
          connector: {
            ...defaultConnector(),
            fetch: async (_, { signal }) => {
              await sleep.sleep(wait);
              signal?.throwIfAborted();
              return new Response(JSON.stringify({ files, unnamed: [] }));
            },
          },
        });
        const cache = new query.Cache({ openStreamer: null });
        const projects = new project.Client({ unary: http, file: http, cache });
        const { stream } = await projects.export(uuid.create(), { encoding: "JSON" });
        return await new Response(stream).text();
      };

      test("should give equal bytes for equal files", async () => {
        const first = await exportFiles({ "a.json": "{}", "b.json": "[]" });
        expect(await exportFiles({ "b.json": "[]", "a.json": "{}" })).toBe(first);
      });

      test("should wait for a slow export with no time limit", async () => {
        const archive = await exportFiles(
          { "a.json": "{}" },
          TimeSpan.milliseconds(50),
        );
        expect(archive).toContain("a.json");
      });
    });

    test("should list a link that the files leave out", async () => {
      const proj = await client.projects.create({ name: `export-${id.create()}` });
      const range = await client.ranges.create({
        name: `Fill ${id.create()}`,
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const view = await client.panels.create({
        key: uuid.create(),
        name: "Controls",
        project: proj.key,
        root: {
          variant: "leaf",
          tabs: [
            {
              key: uuid.create(),
              variant: "resource",
              resource: ranger.resourceID(range.key),
            },
          ],
        },
      });
      const { unnamed } = await client.projects.export(proj.key, { encoding: "JSON" });
      expect(unnamed).toEqual([
        {
          path: `projects/${proj.name.toLowerCase()}/panels/controls.json`,
          record: panel.resourceID(view.key),
          field: "root.tabs.0.resource",
          target: ranger.resourceID(range.key),
          name: range.name,
        },
      ]);
    });
  });
  describe("import", () => {
    test("should report both byte counts for an oversized bundle", async () => {
      const file = new Blob([new Uint8Array((32 << 20) + 1)]);
      const result = client.projects.import(file, { filename: "Project.zip" });
      await expect(result).rejects.toBeInstanceOf(TooLargeError);
      await expect(result).rejects.toMatchObject({
        message:
          "the file has 33,554,433 bytes, and an import takes at most 33,554,432",
        cause: expect.any(RequestTooLarge),
      });
    });

    test.runIf(runtime.RUNTIME === "node")(
      "should report a 413 without guessing the limit for a streamed bundle",
      async () => {
        const file = new Blob([new Uint8Array(REQUEST_SIZE_LIMIT + 1)]);
        const result = client.projects.import(file.stream(), {
          filename: "Project.zip",
        });
        await expect(result).rejects.toBeInstanceOf(TooLargeError);
        await expect(result).rejects.toMatchObject({
          message: "the Core or a proxy on the way refused the file as too large",
          cause: expect.any(RequestTooLarge),
        });
      },
    );

    test("imports an exported bundle back as a fresh project", async () => {
      const src = await client.projects.create({ name: `import-${id.create()}` });
      const l = await client.logs.create({ project: src.key, name: "Metrics" });
      await client.panels.create({
        key: uuid.create(),
        name: "Controls",
        project: src.key,
        root: {
          variant: "leaf",
          tabs: [
            {
              key: uuid.create(),
              variant: "resource",
              resource: log.resourceID(l.key),
            },
          ],
        },
      });
      const { stream } = await client.projects.export(src.key, { encoding: "JSON" });
      const bundle = new Uint8Array(await new Response(stream).arrayBuffer());
      const imported = await client.projects.import(bundle, {
        filename: `${src.name}.zip`,
        renameIfTaken: true,
      });
      expect(imported.key).not.toEqual(src.key);
      expect(imported.name).toEqual(`${src.name} (1)`);
      const logs = await client.logs.retrieve({ projects: [imported.key] });
      const panels = await client.panels.retrieve({ projects: [imported.key] });
      expect([...logs, ...panels].map(({ name }) => name).sort()).toEqual([
        "Controls",
        "Metrics",
      ]);
    });

    test("accepts the deprecated fileName option", async () => {
      const src = await client.projects.create({ name: `import-${id.create()}` });
      const { stream } = await client.projects.export(src.key, { encoding: "JSON" });
      const bundle = new Uint8Array(await new Response(stream).arrayBuffer());
      const legacy = { fileName: `${src.name}.zip`, renameIfTaken: true };
      const imported = await client.projects.import(bundle, legacy);
      expect(imported.name).toEqual(`${src.name} (1)`);
    });

    test("recreates group directories as groups", async () => {
      const src = await client.projects.create({ name: `import-${id.create()}` });
      const g = await client.groups.create({
        parent: project.resourceID(src.key),
        name: "Propulsion",
      });
      const l = await client.logs.create({ project: src.key, name: "Pressure" });
      await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
      const { stream } = await client.projects.export(src.key, { encoding: "JSON" });
      const bundle = new Uint8Array(await new Response(stream).arrayBuffer());
      const imported = await client.projects.import(bundle, {
        filename: `${src.name}.zip`,
        renameIfTaken: true,
      });
      const groups = await client.groups.retrieve({
        parents: [project.resourceID(imported.key)],
      });
      expect(groups.map(({ name }) => name)).toEqual(["Propulsion"]);
      const logs = await client.logs.retrieve({ groups: [groups[0].key] });
      expect(logs.map(({ name }) => name)).toEqual(["Pressure"]);
    });

    test("rejects an archive that is no export of a project", async () => {
      // The 22-byte end-of-central-directory record alone: a valid, empty archive.
      const emptyArchive = new Uint8Array(22);
      emptyArchive.set([0x50, 0x4b, 0x05, 0x06]);
      await expect(
        client.projects.import(emptyArchive, { filename: "Empty.zip" }),
      ).rejects.toThrow("bundle holds no synnax.json");
    });
  });

  describe("cache", () => {
    test("should report a project that another client deletes", async () => {
      const created = await client.projects.create({ name: `deleted-${id.create()}` });
      const other = createTestClient();
      await other.projects.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.projects.onDelete((key) => deleted.push(key));
      await client.projects.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
