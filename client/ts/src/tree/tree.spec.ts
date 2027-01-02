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
} from "@synnaxlabs/freighter";
import { binary, id, sleep, TimeSpan, TimeStamp, url, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { impact } from "@/impact";
import {
  NotFoundError,
  PlanChangedError,
  TooLargeError,
  ValidationError,
} from "@/index";
import { log } from "@/log";
import { panel } from "@/panel";
import type { project } from "@/project";
import { ranger } from "@/ranger";
import { createTestClient } from "@/testutil";
import { tree } from "@/tree";

const client = createTestClient();

/** Returns a hash that no commit has. */
const createCommit = (): string =>
  Array.from({ length: 40 }, () => Math.floor(Math.random() * 16).toString(16)).join(
    "",
  );

interface Rig {
  project: project.Project;
  log: log.Log;
  unit: tree.Unit;
}

const EVENTS = "logs/events.json";

/** Returns the text of the file of the log with fields set. */
const editText = (text: string, fields: Record<string, unknown>): string =>
  JSON.stringify({ ...JSON.parse(text), ...fields });

/** Creates a project with one log, and the unit with their files. */
const createRig = async (): Promise<Rig> => {
  const project = await client.projects.create({ name: `Stand ${id.create()}` });
  const created = await client.logs.create({ name: "Events", project: project.key });
  const path = `projects/${project.name.toLowerCase()}`;
  const events = await new Response(
    await client.imex.export(log.resourceID(created.key), { encoding: "JSON" }),
  ).text();
  return {
    project,
    log: created,
    unit: {
      path,
      project: project.key,
      commit: createCommit(),
      files: {
        [`${path}/project.json`]: JSON.stringify({
          type: "project",
          version: 4,
          name: project.name,
        }),
        [`${path}/${EVENTS}`]: events,
      },
    },
  };
};

/** Returns the next commit of unit, with fields set in the file of its log. */
const editUnit = (unit: tree.Unit, fields: Record<string, unknown>): tree.Unit => {
  const file = `${unit.path}/${EVENTS}`;
  return {
    ...unit,
    commit: createCommit(),
    files: { ...unit.files, [file]: editText(unit.files[file], fields) },
    base: { commit: unit.commit, files: unit.files },
  };
};

/** Plans unit with options and applies the plan. */
const planAndApply = async (
  unit: tree.Unit,
  options?: tree.PlanOptions,
): Promise<impact.UnitPlan> => {
  const { token } = await client.tree.plan(unit, options);
  return await client.tree.apply(unit, { ...options, token });
};

/**
 * Returns the timestamp precision of a log in the Core. It reads with a new client,
 * since the cache of another one can be behind.
 */
const retrievePrecision = async (key: log.Key): Promise<number> =>
  (await createTestClient().logs.retrieve(key)).timestampPrecision;

describe("Tree", () => {
  describe("export", () => {
    it("should export only the projects that the call names", async () => {
      const { project, unit } = await createRig();
      const { files, unnamed } = await client.tree.export({ projects: [project.key] });
      const events = `${unit.path}/${EVENTS}`;
      expect(Object.keys(files).sort()).toEqual(
        [events, `${unit.path}/project.json`, "synnax.json"].sort(),
      );
      // A tree names the text style, and an export of one log holds its key.
      expect(JSON.parse(files[events])).toEqual({
        ...JSON.parse(unit.files[events]),
        text_style: { type: "named", key: "Label" },
      });
      expect(unnamed).toEqual([]);
    });

    it("should export the records in no project", async () => {
      const { unit } = await createRig();
      const paths = Object.keys((await client.tree.export({ global: true })).files);
      expect(paths).toContain("colors/colors.json");
      expect(paths).not.toContain(`${unit.path}/${EVENTS}`);
    });

    it("should export every record with no options", async () => {
      const { unit } = await createRig();
      const paths = Object.keys((await client.tree.export()).files);
      expect(paths).toContain("colors/colors.json");
      expect(paths).toContain(`${unit.path}/${EVENTS}`);
    });

    it("should list a link that the files leave out", async () => {
      const { project, unit } = await createRig();
      const fill = await client.ranges.create({
        name: "Fill 1",
        timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(1)),
      });
      const target = ranger.resourceID(fill.key);
      const view = await client.panels.create({
        name: "Operations",
        project: project.key,
        root: {
          variant: "leaf",
          tabs: [{ key: uuid.create(), variant: "resource", resource: target }],
        },
      });
      const { files, unnamed } = await client.tree.export({ projects: [project.key] });
      const path = `${unit.path}/panels/operations.json`;
      expect(files[path]).not.toContain(fill.key);
      expect(unnamed).toEqual([
        {
          path,
          record: panel.resourceID(view.key),
          field: "root.tabs.0.resource",
          target,
          name: "Fill 1",
        },
      ]);
    });

    it("should wait for a slow export with no time limit", async () => {
      const answer = { files: { "logs/events.json": "{}\n" }, unnamed: [] };
      const http = new HTTPClient({
        endpoint: new url.URL({ host: "localhost", port: 1 }),
        codec: binary.JSON_CODEC,
        timeout: TimeSpan.milliseconds(1),
        connector: {
          ...defaultConnector(),
          fetch: async (_, { signal }) => {
            await sleep.sleep(TimeSpan.milliseconds(50));
            signal?.throwIfAborted();
            return new Response(JSON.stringify(answer));
          },
        },
      });
      const slow = new tree.Client({ unary: http, file: http });
      expect(await slow.export()).toEqual(answer);
    });

    it("should throw for a project that does not exist", async () => {
      await expect(
        client.tree.export({ projects: [crypto.randomUUID()] }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("schema", () => {
    it("should return one JSON Schema that knows the types of the files", async () => {
      const schema = JSON.parse(await client.tree.schema());
      expect(schema.$schema).toBe("https://json-schema.org/draft/2020-12/schema");
      expect(schema.properties.type.enum).toEqual(
        expect.arrayContaining(["log", "modbus_read", "project"]),
      );
    });
  });

  describe("find", () => {
    it("should find the project by its name, then its last commit", async () => {
      const { project, unit } = await createRig();
      const req = { path: unit.path, projects: { [unit.path]: project.name } };
      expect(await client.tree.find(req)).toEqual({
        project: project.key,
        candidates: [],
      });
      await planAndApply(unit);
      expect(await client.tree.find(req)).toEqual({
        project: project.key,
        commit: unit.commit,
        commitPath: unit.path,
        candidates: [],
      });
    });

    it("should return no project for a name that the Core does not have", async () => {
      const path = `projects/${id.create()}`;
      const found = await client.tree.find({ path, projects: { [path]: id.create() } });
      expect(found.project).toBeUndefined();
    });
  });

  describe("plan and apply", () => {
    it("should make a new project", async () => {
      const name = `Stand ${id.create()}`;
      const { unit } = await createRig();
      const project = unit.files[`${unit.path}/project.json`];
      const path = `projects/${name.toLowerCase()}`;
      const plan = await planAndApply({
        path,
        newProject: true,
        commit: createCommit(),
        files: {
          [`${path}/project.json`]: editText(project, { name }),
          [`${path}/${EVENTS}`]: unit.files[`${unit.path}/${EVENTS}`],
        },
      });
      expect(plan.project).toBeUndefined();
      expect((await client.projects.retrieve({ name })).name).toEqual(name);
    });

    it("should refuse the folder of a project with no project", async () => {
      const { unit } = await createRig();
      await expect(client.tree.plan({ ...unit, project: undefined })).rejects.toThrow(
        new ValidationError(`${unit.path} needs a project, or newProject`),
      );
    });

    it("should write what changed in a file since the last apply", async () => {
      const { log, unit } = await createRig();
      expect((await planAndApply(unit)).lines).toEqual([]);
      const next = editUnit(unit, { timestamp_precision: 1 });
      const plan = await client.tree.plan(next);
      expect(plan.lines).toHaveLength(1);
      expect(plan.lines[0]).toMatchObject({
        path: EVENTS,
        change: "update",
        side: "files",
        choice: "apply",
      });
      await client.tree.apply(next, { token: plan.token });
      expect(await retrievePrecision(log.key)).toEqual(1);
      await expect
        .poll(async () => (await client.logs.retrieve(log.key)).timestampPrecision)
        .toEqual(1);
    });

    it("should leave the Core as it is where a pick keeps it", async () => {
      const { log, unit } = await createRig();
      await planAndApply(unit);
      const next = editUnit(unit, { timestamp_precision: 1 });
      const { lines } = await planAndApply(next, {
        picks: [{ path: EVENTS, choice: "keep" }],
      });
      expect(lines[0].choice).toEqual("keep");
      expect(await retrievePrecision(log.key)).toEqual(3);
    });

    it("should refuse a token of a plan that changed", async () => {
      const { unit } = await createRig();
      await planAndApply(unit);
      const { token } = await client.tree.plan(
        editUnit(unit, { timestamp_precision: 1 }),
      );
      await expect(
        client.tree.apply(editUnit(unit, { timestamp_precision: 4 }), { token }),
      ).rejects.toThrow(PlanChangedError);
    });

    it("should refuse two picks for one path", async () => {
      const { unit } = await createRig();
      const pick = { path: EVENTS, choice: "keep" } as const;
      await expect(client.tree.plan(unit, { picks: [pick, pick] })).rejects.toThrow(
        new ValidationError(`two picks for the path ${EVENTS}`),
      );
    });

    it("should name the file that the Core cannot read", async () => {
      const { unit } = await createRig();
      await expect(
        client.tree.plan(editUnit(unit, { timestamp_precision: "many" })),
      ).rejects.toThrow(EVENTS);
    });

    it("should refuse files that are too large for one request", async () => {
      const { unit } = await createRig();
      const noise = Array.from({ length: 600_000 }, () =>
        Math.random().toString(36),
      ).join("");
      await expect(client.tree.plan(editUnit(unit, { noise }))).rejects.toThrow(
        TooLargeError,
      );
    });
  });

  describe("copies", () => {
    /** Returns the export of a project with one device, which the Core then deletes. */
    const createArchive = async () => {
      const suffix = id.create();
      const rack = await client.racks.create({
        name: `tree-copy-${suffix}`,
        integrations: ["modbus"],
      });
      const project = await client.projects.create({ name: `Stand ${suffix}` });
      const name = `PLC ${suffix}`;
      const server = await client.modbus.servers.create({
        rack: rack.key,
        name,
        project: project.key,
        connection: { transport: "tcp", address: { host: "10.0.0.4", port: 502 } },
      });
      const { stream } = await client.projects.export(project.key, {
        encoding: "JSON",
      });
      const archive = await new Response(stream).blob();
      await client.modbus.servers.delete(server.key);
      const path = `projects/${project.name.toLowerCase()}/devices/${name.toLowerCase()}.json`;
      const confirm: impact.CopyPick = { path, choice: "apply", rack: rack.key };
      return { archive, project, name, path, confirm };
    };
    const OPTIONS = { filename: "Stand.zip", renameIfTaken: true };

    it("should list a device that no pick confirms, and make none", async () => {
      const { archive, path } = await createArchive();
      const { lines } = await client.tree.planCopy(archive, OPTIONS);
      expect(lines).toEqual([expect.objectContaining({ path, choice: "keep" })]);
    });

    it("should make the project with the devices that the plan showed", async () => {
      const { archive, project, name, path, confirm } = await createArchive();
      const options = { ...OPTIONS, picks: [confirm] };
      const { lines, token } = await client.tree.planCopy(archive, options);
      expect(lines).toEqual([expect.objectContaining({ path, choice: "apply" })]);
      const copy = await client.tree.applyCopy(archive, { ...options, token });
      expect(copy.name).toEqual(`${project.name} (1)`);
      const device = await client.modbus.servers.retrieve({ name });
      expect(device.project).toEqual(copy.key);
    });

    it("should refuse the token of a plan with other picks", async () => {
      const { archive, confirm } = await createArchive();
      const { token } = await client.tree.planCopy(archive, OPTIONS);
      await expect(
        client.tree.applyCopy(archive, { ...OPTIONS, picks: [confirm], token }),
      ).rejects.toThrow(PlanChangedError);
    });

    it("should refuse two picks for one path", async () => {
      const { archive, path, confirm } = await createArchive();
      await expect(
        client.tree.planCopy(archive, { ...OPTIONS, picks: [confirm, confirm] }),
      ).rejects.toThrow(new ValidationError(`two picks for the path ${path}`));
    });

    it("should refuse an archive that is too large for one request", async () => {
      const archive = new Blob([new Uint8Array(REQUEST_SIZE_LIMIT + 1)]);
      await expect(client.tree.planCopy(archive, OPTIONS)).rejects.toThrow(
        TooLargeError,
      );
    });
  });
});
