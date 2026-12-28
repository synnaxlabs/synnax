// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { icd } from "@/icd";
import { NotCachedError, NotFoundError, PathError, ValidationError } from "@/index";
import { task } from "@/task";
import {
  createTestClient,
  expectLive,
  expectUsesFetchOnlyOnMatch,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

interface Problem {
  path: string;
  message: string;
}

const problemsOf = (errors: PathError[]): Problem[] =>
  errors.map(({ path, error }) => ({ path: path.join("."), message: error.message }));

const createNew = (name: string = `ICD ${id.create()}`): icd.New => ({
  name,
  messages: [
    {
      name: "Status",
      payload: {
        format: "binary",
        identifier: { type: "can", id: 0x101, extended: false, fd: false },
        length: 8,
        fields: [
          { kind: "unsigned", name: "state", startBit: 0, bitLength: 8 },
          {
            kind: "integer",
            name: "temperature",
            startBit: 8,
            bitLength: 16,
            scale: 0.1,
            units: "degC",
            default: "250",
          },
        ],
      },
    },
  ],
});

describe("icd", () => {
  describe("create", () => {
    it.each(["j1939", "fast_packet"] as const)(
      "should keep the %s transport of a CAN message",
      async (type) => {
        const identifier: icd.CANIdentifier = {
          type: "can",
          id: 0x18feca00,
          extended: true,
          fd: false,
          bitrateSwitched: false,
          transport: { type },
        };
        const { key } = await client.icds.create({
          name: `Vessel ${id.create()}`,
          messages: [
            {
              name: "Faults",
              payload: { format: "binary", identifier, length: 43, fields: [] },
            },
          ],
        });
        const { messages } = await client.icds.retrieve({ key });
        expect(messages[0].payload).toMatchObject({ identifier });
      },
    );

    it("should create an ICD with a CAN message", async () => {
      const name = `ICD ${id.create()}`;
      const ic = await client.icds.create(createNew(name));
      expect(ic.key).not.toEqual("");
      expect(ic.name).toEqual(name);
      expect(ic.messages).toHaveLength(1);
      const [msg] = ic.messages;
      expect(msg).toMatchObject({
        name: "Status",
        payload: {
          format: "binary",
          identifier: {
            type: "can",
            id: 0x101,
            extended: false,
            fd: false,
            transport: { type: "frame" },
          },
          length: 8,
        },
      });
      const { fields } = msg.payload;
      expect(fields).toHaveLength(2);
      expect(fields[1]).toMatchObject({
        name: "temperature",
        startBit: 8,
        bitLength: 16,
        kind: "integer",
        scale: 0.1,
        units: "degC",
        default: "250",
      });
      const keys = [msg.key, ...fields.map((f) => f.key)];
      expect(new Set(keys).size).toEqual(keys.length);
    });

    it("should create a text message with the default delimiter", async () => {
      const ic = await client.icds.create({
        name: `Text ${id.create()}`,
        messages: [
          {
            name: "Line",
            payload: {
              format: "text",
              prefix: "$T",
              fields: [
                { encoding: "delimited", name: "temp", position: 1, default: 0.5 },
                { encoding: "tagged", name: "rh", tag: "RH=" },
              ],
            },
          },
        ],
      });
      const [msg] = ic.messages;
      expect(msg).toMatchObject({
        payload: {
          format: "text",
          delimiter: ",",
          prefix: "$T",
          fields: [
            {
              encoding: "delimited",
              name: "temp",
              position: 1,
              scale: 1,
              default: 0.5,
            },
            { encoding: "tagged", name: "rh", tag: "RH=" },
          ],
        },
      });
    });

    it("should create a JSON message with each field type", async () => {
      const match: icd.JSONMatch = {
        type: "unsigned",
        pointer: "/seq",
        value: "18446744073709551615",
      };
      const present: icd.JSONMatch = { type: "present", pointer: "/fault" };
      const ic = await client.icds.create({
        name: `JSON ${id.create()}`,
        messages: [
          {
            name: "Reading",
            payload: {
              format: "json",
              match,
              fields: [
                { type: "float", name: "temp", pointer: "/temp", scale: 0.1 },
                { type: "integer", name: "delta", pointer: "/delta" },
                { type: "unsigned", name: "count", pointer: "/count" },
                { type: "string", name: "state", pointer: "/state" },
                { type: "boolean", name: "armed", pointer: "/armed" },
                {
                  type: "timestamp",
                  name: "time",
                  pointer: "/ts",
                  timeFormat: "unix_ms",
                },
                { type: "json", name: "raw", pointer: "/raw" },
                { type: "uuid", name: "id", pointer: "/id" },
                { type: "bytes", name: "blob", pointer: "/blob" },
              ],
            },
          },
          {
            name: "Fault",
            payload: {
              format: "json",
              match: present,
              fields: [{ type: "string", name: "fault", pointer: "/fault" }],
            },
          },
        ],
      });
      expect(await client.icds.retrieve(ic.key)).toEqual(ic);
      expect(ic.messages[1].payload).toMatchObject({ format: "json", match: present });
      expect(ic.messages[0].payload).toMatchObject({
        format: "json",
        match,
        fields: [
          { type: "float", pointer: "/temp", scale: 0.1 },
          { type: "integer", pointer: "/delta" },
          { type: "unsigned", pointer: "/count" },
          { type: "string", pointer: "/state", scale: 1 },
          { type: "boolean", pointer: "/armed" },
          { type: "timestamp", pointer: "/ts", timeFormat: "unix_ms" },
          { type: "json", pointer: "/raw" },
          { type: "uuid", pointer: "/id" },
          { type: "bytes", pointer: "/blob" },
        ],
      });
    });

    it("should keep the states, enum values, and defaults of JSON fields", async () => {
      const armed = await client.enumerations.create({
        name: `armed-${id.create()}`,
        entries: [
          { key: "off", value: 0, name: "Off" },
          { key: "on", value: 1, name: "On" },
        ],
      });
      const fields: z.input<typeof icd.jsonFieldZ>[] = [
        { type: "float", name: "level", pointer: "/level", default: -1.5 },
        {
          type: "integer",
          name: "delta",
          pointer: "/delta",
          default: "9223372036854775807",
        },
        {
          type: "unsigned",
          name: "count",
          pointer: "/count",
          default: "18446744073709551614",
        },
        {
          type: "string",
          name: "state",
          pointer: "/state",
          enumValues: [{ label: "on", value: "ON" }],
          default: "OFF",
        },
        {
          type: "boolean",
          name: "armed",
          pointer: "/armed",
          states: {
            enumeration: armed.key,
            words: [
              { text: "yes", entry: "on" },
              { text: "no", entry: "off" },
            ],
          },
          default: false,
        },
        {
          type: "timestamp",
          name: "time",
          pointer: "/ts",
          timeFormat: "unix_ns",
          default: { type: "constant", value: new TimeStamp(2n ** 62n + 1n) },
        },
        {
          type: "timestamp",
          name: "sent",
          pointer: "/sent",
          timeFormat: "iso8601",
          default: { type: "now" },
        },
        {
          type: "json",
          name: "config",
          pointer: "/config",
          default: '{"set_point": 1, "modeName": "auto"}',
        },
        {
          type: "uuid",
          name: "device",
          pointer: "/device",
          default: { type: "constant", value: uuid.create() },
        },
        {
          type: "uuid",
          name: "request",
          pointer: "/request",
          default: { type: "random" },
        },
        {
          type: "bytes",
          name: "raw",
          pointer: "/raw",
          default: "AQI=",
        },
      ];
      const ic = await client.icds.create({
        name: `Defaults ${id.create()}`,
        messages: [{ name: "Reading", payload: { format: "json", fields } }],
      });
      const retrieved = await client.icds.retrieve(ic.key);
      expect(retrieved).toEqual(ic);
      expect(retrieved.messages[0].payload).toMatchObject({ format: "json", fields });
    });

    it("should keep the NaN default of a float field", async () => {
      const level: z.input<typeof icd.jsonFieldZ> = {
        type: "float",
        name: "level",
        pointer: "/level",
        default: NaN,
      };
      const ic = await client.icds.create({
        name: `NaN default ${id.create()}`,
        messages: [{ name: "Reading", payload: { format: "json", fields: [level] } }],
      });
      const stored = await createTestClient().icds.retrieve(ic.key);
      expect(stored.messages[0].payload).toMatchObject({
        format: "json",
        fields: [{ default: NaN }],
      });
    });

    it("should keep every digit of large binary defaults and of JSON text", async () => {
      const text = '{"id": 9007199254740993}';
      const ic = await client.icds.create({
        name: `Exact ${id.create()}`,
        messages: [
          {
            name: "Frame",
            payload: {
              format: "binary",
              length: 16,
              fields: [
                {
                  kind: "unsigned",
                  name: "max",
                  bitLength: 64,
                  default: "18446744073709551615",
                },
                {
                  kind: "unsigned",
                  name: "odd",
                  startBit: 64,
                  bitLength: 64,
                  default: "9007199254740993",
                },
              ],
            },
          },
          {
            name: "Document",
            payload: {
              format: "json",
              fields: [{ type: "json", name: "doc", pointer: "/doc", default: text }],
            },
          },
        ],
      });
      const [frame, document] = (await client.icds.retrieve(ic.key)).messages;
      expect(frame.payload).toMatchObject({
        fields: [{ default: "18446744073709551615" }, { default: "9007199254740993" }],
      });
      expect(document.payload).toMatchObject({ fields: [{ default: text }] });
    });

    it("should create multiple ICDs", async () => {
      const created = [createNew(), createNew()];
      const ics = await client.icds.create(created);
      expect(ics.map((i) => i.name)).toEqual(created.map((i) => i.name));
      expect(ics[0].key).not.toEqual(ics[1].key);
    });

    it("should refuse an ICD whose key exists", async () => {
      const ic = await client.icds.create(createNew());
      const create = client.icds.create({ ...ic, name: `Replaced ${id.create()}` });
      await expect(create).rejects.toThrow(`icd ${ic.key} already exists`);
      expect((await client.icds.retrieve(ic.key)).name).toEqual(ic.name);
    });

    it("should store an ICD that has problems", async () => {
      const ic = await client.icds.create({
        name: id.create(),
        messages: [
          { name: "Mode", payload: { format: "binary" } },
          { name: "Mode", payload: { format: "binary" } },
        ],
      });
      expect((await client.icds.retrieve(ic.key)).messages).toHaveLength(2);
    });
  });

  describe("check", () => {
    it("should return no problems for a valid ICD", async () => {
      expect(await client.icds.check(createNew())).toEqual([]);
    });

    it("should return each problem as a path error of a validation error", async () => {
      const problems = [
        ...(await client.icds.check({
          name: "ICD",
          messages: [{ name: "", payload: { format: "binary" } }],
        })),
        ...(await client.icds.check({
          name: "ICD",
          messages: [
            { name: "Mode", payload: { format: "binary" } },
            { name: "Mode", payload: { format: "binary" } },
          ],
        })),
      ];
      expect(problems).toHaveLength(2);
      for (const p of problems) {
        expect(p).toBeInstanceOf(PathError);
        expect(p.error).toBeInstanceOf(ValidationError);
      }
    });

    it("should return every problem with its path", async () => {
      const problems = await client.icds.check({
        name: id.create(),
        messages: [
          { name: "Mode", payload: { format: "binary" } },
          { name: "Mode", payload: { format: "binary" } },
          {
            name: "Status",
            payload: {
              format: "binary",
              length: 8,
              fields: [
                { kind: "unsigned", name: "rpm", startBit: 0, bitLength: 8, scale: 0 },
              ],
            },
          },
        ],
      });
      expect(problemsOf(problems)).toEqual([
        { path: "messages.1.name", message: 'duplicate message name "Mode"' },
        {
          path: "messages.2.payload.fields.0.scale",
          message: "scale must be non-zero",
        },
      ]);
    });

    it("should return a problem from the Core with a camel case path", async () => {
      const problems = await client.icds.check({
        name: "ICD",
        messages: [
          {
            name: "Frame",
            payload: {
              format: "binary",
              identifier: {
                type: "can",
                id: 1,
                extended: false,
                fd: false,
                bitrateSwitched: true,
              },
            },
          },
        ],
      });
      expect(problemsOf(problems)).toEqual([
        {
          path: "messages.0.payload.identifier.bitrateSwitched",
          message: "only a CAN FD frame can switch bitrates",
        },
      ]);
    });

    it("should return the problems with the pointers of a JSON message", async () => {
      const problems = await client.icds.check({
        name: "ICD",
        messages: [
          {
            name: "Reading",
            payload: {
              format: "json",
              fields: [
                { type: "float", name: "a", pointer: "/v" },
                { type: "string", name: "b", pointer: "/v/x", scale: 2 },
              ],
            },
          },
        ],
      });
      expect(problemsOf(problems)).toEqual([
        {
          path: "messages.0.payload.fields.1.pointer",
          message: 'pointer "/v/x" is inside the value of field "a"',
        },
        {
          path: "messages.0.payload.fields.1.scale",
          message: "only a number field can scale",
        },
      ]);
    });

    it.each<[string, z.input<typeof icd.payloadZ>]>([
      [
        "binary",
        {
          format: "binary",
          length: 8,
          fields: [{ kind: "float", name: "level", bitLength: 64, default: Infinity }],
        },
      ],
      [
        "text",
        {
          format: "text",
          fields: [
            { encoding: "delimited", name: "level", position: 1, default: Infinity },
          ],
        },
      ],
      [
        "JSON",
        {
          format: "json",
          fields: [
            { type: "float", name: "level", pointer: "/level", default: Infinity },
          ],
        },
      ],
    ])(
      "should return a problem for an infinite default of a %s field",
      async (_, payload) => {
        const problems = await client.icds.check({
          name: "ICD",
          messages: [{ name: "Reading", payload }],
        });
        expect(problemsOf(problems)).toEqual([
          {
            path: "messages.0.payload.fields.0.default",
            message: "default cannot be infinite",
          },
        ]);
      },
    );

    it("should return the problems with a rule of the schema", async () => {
      const problems = await client.icds.check({
        name: "ICD",
        messages: [{ name: "", payload: { format: "binary" } }],
      });
      expect(problemsOf(problems)).toEqual([
        {
          path: "messages.0.name",
          message: "name is required",
        },
      ]);
    });

    it("should name the field of a broken range rule", async () => {
      const problems = await client.icds.check({
        name: "ICD",
        messages: [
          {
            name: "M",
            payload: {
              format: "binary",
              fields: [{ kind: "unsigned", name: "a", bitLength: 65 }],
            },
          },
        ],
      });
      expect(problemsOf(problems)).toEqual([
        {
          path: "messages.0.payload.fields.0.bitLength",
          message: "bit length must be less than or equal to 64",
        },
      ]);
    });

    it("should not save the ICD", async () => {
      const ic = icd.icdZ.parse(createNew());
      await client.icds.check(ic);
      await expect(client.icds.retrieve(ic.key)).rejects.toThrow(NotFoundError);
    });
  });

  describe("retrieve", () => {
    it("should retrieve an ICD by key", async () => {
      const ic = await client.icds.create(createNew());
      const retrieved = await client.icds.retrieve(ic.key);
      expect(retrieved).toEqual(ic);
    });

    it("should retrieve multiple ICDs by key", async () => {
      const ics = await client.icds.create([createNew(), createNew()]);
      const retrieved = await client.icds.retrieve(ics.map((i) => i.key));
      expect(retrieved.map((i) => i.name).sort()).toEqual(
        ics.map((i) => i.name).sort(),
      );
    });

    it("should search for ICDs by name", async () => {
      const name = `${id.create()} ICD`;
      const ic = await client.icds.create(createNew(name));
      const res = await client.icds.retrieve({ searchTerm: name });
      expect(res.map((i) => i.key)).toContain(ic.key);
    });
  });

  describe("projects", () => {
    it("should retrieve the ICDs of a project", async () => {
      const project = await client.projects.create({ name: `stand_3 ${id.create()}` });
      const inProject = await client.icds.create({
        name: "Flow meter",
        project: project.key,
      });
      await client.icds.create({ name: id.create() });
      expect(inProject.project).toEqual(project.key);
      const retrieved = await createTestClient().icds.retrieve({
        where: { projects: [project.key] },
      });
      expect(retrieved.map((i) => i.key)).toEqual([inProject.key]);
    });
  });

  describe("uses", () => {
    const createJSON = async (c = client): Promise<icd.ICD> =>
      await c.icds.create({
        name: `Plant ${id.create()}`,
        messages: [{ name: "Setpoint", payload: { format: "json", fields: [] } }],
      });

    it("should retrieve empty uses for an ICD that no task uses", async () => {
      const ic = await createJSON();
      expect(
        (await client.icds.retrieve({ key: ic.key, includeUses: true })).uses,
      ).toEqual([]);
      expect((await client.icds.retrieve(ic.key)).uses).toBeUndefined();
    });

    it("should update the uses of an ICD as a task uses it", async () => {
      const c = createTestClient();
      await waitForStreamLive(c.connection);
      const ic = await createJSON(c);
      const q = { key: ic.key, includeUses: true };
      const off = c.icds.watch(q).onChange(() => {});
      try {
        expect((await c.icds.retrieve(q)).uses).toEqual([]);
        const rack = await c.racks.create({ name: "uses" });
        const t = await rack.createTask({
          name: `Setpoints ${id.create()}`,
          type: "kafka_write",
          config: {
            targets: [
              {
                key: "plant",
                topic: "plant",
                icd: ic.key,
                message: { message: ic.messages[0].key },
              },
            ],
          },
        });
        await expect
          .poll(() => expectLive(c.icds.watch(q).getCached()).uses)
          .toEqual([task.resourceID(t.key)]);
        await c.tasks.delete(t.key);
        await expect
          .poll(() => expectLive(c.icds.watch(q).getCached()).uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it("should list an ICD in a query for uses before its batch commits", async () => {
      const list = client.icds.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        await list.retrieve();
        const create = client.icds.createRequest({ name: id.create(), messages: [] });
        const [{ key }] = create.payload.icds;
        await client.batch.send([create], {
          onOptimistic: async () =>
            await expect
              .poll(() => list.getCached()?.records.find((i) => i.key === key)?.uses)
              .toEqual([]),
        });
      } finally {
        off();
      }
    });

    it(
      "should fetch a list that reads uses again only for a foreign ICD it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const [key, otherKey] = [uuid.create(), uuid.create()];
        const create = async (k: string) =>
          (await client.icds.create({ key: k, name: id.create(), messages: [] })).key;
        await expectUsesFetchOnlyOnMatch({
          route: "/icd/retrieve",
          watchMatched: (c) =>
            c.icds.watch({ where: { key: { in: [key] } }, includeUses: true }),
          watchForeign: (c) => c.icds.watch({ where: { key: { in: [otherKey] } } }),
          createMatched: async () => await create(key),
          createForeign: async () => await create(otherKey),
        });
      },
    );
  });

  describe("rename", () => {
    it("should rename an ICD", async () => {
      const ic = await client.icds.create(createNew());
      const renamed = `Renamed ${id.create()}`;
      await client.icds.rename(ic.key, renamed);
      const retrieved = await client.icds.retrieve(ic.key);
      expect(retrieved.name).toEqual(renamed);
      expect(retrieved.messages).toEqual(ic.messages);
    });
  });

  describe("dispatch", () => {
    it("should set a value inside a message payload", async () => {
      const ic = await client.icds.create(createNew());
      const [msg] = ic.messages;
      const [field] = msg.payload.fields;
      const path = ["messages", msg.key, "payload", "fields", field.key, "bitLength"];
      expect(await client.icds.dispatch(ic.key, icd.set({ path, value: 12 }))).toBe(
        true,
      );
      const stored = await createTestClient().icds.retrieve(ic.key);
      expect(stored.messages[0].payload.fields[0]).toMatchObject({ bitLength: 12 });
    });

    it("should insert and move messages", async () => {
      const ic = await client.icds.create(createNew());
      const line: icd.Message = {
        key: uuid.create(),
        name: "Line",
        payload: { format: "text", delimiter: ",", prefix: "", fields: [] },
        replies: [],
      };
      await client.icds.dispatch(ic.key, [
        icd.insert({ path: ["messages"], value: line, after: ic.messages[0].key }),
        icd.move({ path: ["messages"], key: line.key }),
      ]);
      const stored = await createTestClient().icds.retrieve(ic.key);
      expect(stored.messages.map(({ name }) => name)).toEqual(["Line", "Status"]);
    });

    it("should remove a message", async () => {
      const ic = await client.icds.create(createNew());
      await client.icds.dispatch(
        ic.key,
        icd.remove({ path: ["messages"], key: ic.messages[0].key }),
      );
      expect((await createTestClient().icds.retrieve(ic.key)).messages).toEqual([]);
    });

    it("should store a dispatch that leaves problems", async () => {
      const ic = await client.icds.create(createNew());
      const [msg] = ic.messages;
      const [state] = msg.payload.fields;
      const path = ["messages", msg.key, "payload", "fields", state.key, "name"];
      await client.icds.dispatch(ic.key, icd.set({ path, value: "temperature" }));
      const stored = await createTestClient().icds.retrieve(ic.key);
      expect(problemsOf(await client.icds.check(stored))).toEqual([
        {
          path: "messages.0.payload.fields.1.name",
          message: 'duplicate field name "temperature"',
        },
      ]);
    });

    it("should drop a dispatch the Core refuses from the cached ICD", async () => {
      const ic = await client.icds.create(createNew());
      await expect(
        client.icds.dispatch(ic.key, icd.set({ path: ["key"], value: uuid.create() })),
      ).rejects.toThrow("[key]: the path names no editable field");
      expect((await client.icds.retrieve(ic.key)).key).toEqual(ic.key);
    });

    it("should throw when the ICD is not cached", async () => {
      const renamed = `Renamed ${id.create()}`;
      const ic = await client.icds.create(createNew());
      await expect(
        createTestClient().icds.dispatch(
          ic.key,
          icd.set({ path: ["name"], value: renamed }),
        ),
      ).rejects.toThrow(NotCachedError);
    });
  });

  describe("batch", () => {
    const rename = (name: string): icd.Action =>
      icd.set({ path: ["name"], value: name });

    it("should create an ICD and insert a message in another in one transaction", async () => {
      const held = await client.icds.create(createNew());
      const added = createNew();
      const create = client.icds.createRequest(added);
      const [{ key }] = create.payload.icds;
      const line: icd.Message = {
        key: uuid.create(),
        name: "Line",
        cycleTime: TimeSpan.milliseconds(100),
        payload: { format: "text", delimiter: ",", prefix: "", fields: [] },
        replies: [],
      };
      await client.batch.send([
        create,
        client.icds.dispatchRequest(
          held.key,
          icd.insert({ path: ["messages"], value: line }),
        ),
      ]);
      for (const c of [client, createTestClient()]) {
        expect((await c.icds.retrieve(key)).name).toEqual(added.name);
        const { messages } = await c.icds.retrieve(held.key);
        expect(messages.map(({ name }) => name)).toEqual(["Line", "Status"]);
        expect(messages[0].cycleTime).toEqual(TimeSpan.milliseconds(100));
      }
    });

    it("should number a taken name with renameIfTaken", async () => {
      const { name } = await client.icds.create(createNew());
      const create = client.icds.createRequest(
        { name, messages: [] },
        { renameIfTaken: true },
      );
      const [{ key }] = create.payload.icds;
      await client.batch.send([create]);
      for (const c of [client, createTestClient()])
        expect((await c.icds.retrieve(key)).name).toBe(`${name} (1)`);
    });

    it("should create and change no ICD when a later dispatch fails", async () => {
      const renamed = `Renamed ${id.create()}`;
      const [held, refused] = await client.icds.create([createNew(), createNew()]);
      const create = client.icds.createRequest(createNew());
      const [{ key }] = create.payload.icds;
      const err = await client.batch
        .send([
          create,
          client.icds.dispatchRequest(held.key, rename(renamed)),
          client.icds.dispatchRequest(
            refused.key,
            icd.set({ path: ["key"], value: uuid.create() }),
          ),
        ])
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(PathError);
      expect(err).toMatchObject({
        path: ["requests", "2"],
        error: expect.any(ValidationError),
        message: expect.stringMatching(
          /^requests\.2: \[key\]: the path names no editable field/,
        ),
      });
      for (const c of [client, createTestClient()]) {
        await expect(c.icds.retrieve(key)).rejects.toThrow(
          new NotFoundError(`icd with key ${key} not found`),
        );
        expect((await c.icds.retrieve(held.key)).name).toEqual(held.name);
        expect((await c.icds.retrieve(refused.key)).key).toEqual(refused.key);
      }
    });

    it("should apply a dispatch at a camelCase path inside a message", async () => {
      const ic = await client.icds.create(createNew());
      const [msg] = ic.messages;
      const [field] = msg.payload.fields;
      const path = ["messages", msg.key, "payload", "fields", field.key, "bitLength"];
      await client.batch.send([
        client.icds.dispatchRequest(ic.key, icd.set({ path, value: 12 })),
      ]);
      const stored = await createTestClient().icds.retrieve(ic.key);
      expect(stored.messages[0].payload.fields[0]).toMatchObject({ bitLength: 12 });
    });

    it("should throw when the ICD of a dispatch is not cached", async () => {
      const renamed = `Renamed ${id.create()}`;
      const ic = await client.icds.create(createNew());
      expect(() =>
        createTestClient().icds.dispatchRequest(ic.key, rename(renamed)),
      ).toThrow(new NotCachedError(`Document ${ic.key} is not cached`));
    });
  });

  describe("import", () => {
    const encode = (text: string): Uint8Array => new TextEncoder().encode(text);

    it("should import messages from a CSV field table", async () => {
      const ic = await client.icds.create({ name: `Import ${id.create()}` });
      const csv = [
        "message,id,length,field,start_bit,bit_length,scale,units",
        "Engine,256,8,Rpm,0,16,0.25,rpm",
        "Engine,256,8,Temp,16,8,1,degC",
      ].join("\n");
      const imported = await client.icds.import(ic.key, encode(csv), "csv");
      expect(imported.key).toEqual(ic.key);
      expect(imported.messages).toHaveLength(1);
      const [msg] = imported.messages;
      expect(msg.name).toEqual("Engine");
      expect(msg.payload).toMatchObject({
        format: "binary",
        fields: [
          { name: "Rpm", startBit: 0, bitLength: 16, scale: 0.25 },
          { name: "Temp" },
        ],
      });
      expect(await client.icds.retrieve(ic.key)).toEqual(imported);
    });

    it("should import messages from a DBC file with value tables", async () => {
      const ic = await client.icds.create({ name: `Import ${id.create()}` });
      const dbc = [
        'VERSION ""',
        "BS_:",
        "BU_: Ecu",
        'VAL_TABLE_ GearTable 0 "Park" 1 "Drive" ;',
        "BO_ 256 Engine: 8 Ecu",
        ' SG_ Rpm : 0|16@1+ (0.25,0) [0|16383.75] "rpm" Ecu',
        "",
      ].join("\n");
      const imported = await client.icds.import(ic.key, encode(dbc), "dbc");
      expect(imported.messages.map((m) => m.name)).toEqual(["Engine"]);
    });

    it("should keep message keys across a second import", async () => {
      const ic = await client.icds.create({ name: `Import ${id.create()}` });
      const csv = encode("message,field,start_bit,bit_length\nEngine,Rpm,0,16");
      const first = await client.icds.import(ic.key, csv, "csv");
      const second = await client.icds.import(ic.key, csv, "csv");
      expect(second.messages[0].key).toEqual(first.messages[0].key);
    });

    it("should reject a document that does not parse", async () => {
      const ic = await client.icds.create({ name: `Import ${id.create()}` });
      await expect(
        client.icds.import(ic.key, encode("color\n"), "csv"),
      ).rejects.toThrow(
        new ValidationError(
          'row 1: unknown column "color": expected message, id, extended, length, ' +
            "field, start_bit, bit_length, byte_order, kind, scale, offset, units, " +
            "min, or max",
        ),
      );
    });

    it("should import a document as a new ICD with the name", async () => {
      const name = `${id.create()} Import`;
      const csv = encode("message,field,start_bit,bit_length\nEngine,Rpm,0,16");
      const imported = await client.icds.import({ name }, csv, "csv");
      expect(imported.name).toEqual(name);
      expect(imported.messages.map((m) => m.name)).toEqual(["Engine"]);
      expect(await client.icds.retrieve(imported.key)).toEqual(imported);
      const named = (await client.icds.retrieve({})).filter((ic) => ic.name === name);
      expect(named.map(({ key }) => key)).toEqual([imported.key]);
    });

    it("should reject an empty name for a new ICD", async () => {
      const csv = encode("message,field,start_bit,bit_length\nEngine,Rpm,0,16");
      await expect(client.icds.import({ name: "" }, csv, "csv")).rejects.toThrow(
        new ValidationError("name is required"),
      );
    });

    it("should create no ICD when the document of a new ICD does not parse", async () => {
      const name = `${id.create()} Import`;
      await expect(
        client.icds.import({ name }, encode("color\n"), "csv"),
      ).rejects.toThrow(
        new ValidationError(
          'row 1: unknown column "color": expected message, id, extended, length, field, start_bit, bit_length, byte_order, kind, scale, offset, units, min, or max',
        ),
      );
      const named = (await client.icds.retrieve({})).filter((ic) => ic.name === name);
      expect(named).toEqual([]);
    });
  });

  describe("delete", () => {
    it("should delete an ICD", async () => {
      const ic = await client.icds.create(createNew());
      await client.icds.delete(ic.key);
      await expect(client.icds.retrieve(ic.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete multiple ICDs", async () => {
      const ics = await client.icds.create([createNew(), createNew()]);
      const keys = ics.map((i) => i.key);
      await client.icds.delete(keys);
      await expect(client.icds.retrieve(keys)).rejects.toThrow(NotFoundError);
    });

    it("should notify another client of a delete", async () => {
      const ic = await client.icds.create(createNew());
      const other = createTestClient();
      await other.connect();
      const deleted: icd.Key[] = [];
      const stop = other.icds.onDelete((key) => deleted.push(key));
      await other.icds.retrieve(ic.key);
      await client.icds.delete(ic.key);
      await expect.poll(() => deleted).toEqual([ic.key]);
      stop();
      await other.close();
    });
  });

  describe("resources", () => {
    it("should find an ICD by its name in a resource search", async () => {
      const name = id.create();
      const ic = await client.icds.create(createNew(name));
      const found = await client.resources.search({ searchTerm: name, types: ["icd"] });
      expect(found.map((r) => r.id)).toContainEqual(icd.resourceID(ic.key));
    });
  });
});
