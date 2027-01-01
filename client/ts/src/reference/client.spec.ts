// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";
import * as z from "zod";

import { channel } from "@/channel";
import type { Synnax } from "@/index";
import { log } from "@/log";
import type { project } from "@/project";
import type { reference } from "@/reference";
import type { resource } from "@/resource";
import { schematic } from "@/schematic";
import { table } from "@/table";
import {
  createTestClient,
  createTestClientWithPolicy,
  type TestPolicy,
} from "@/testutil";

const client = createTestClient();

const nodesZ: z.ZodType<schematic.Node[]> = schematic.nodeZ.array();

const nodeOf = (config: z.input<typeof schematic.nodeConfigZ>): schematic.Node =>
  schematic.nodeZ.parse({ key: "node", position: { x: 0, y: 0 }, config });

const OTHER_CLUSTER = uuid.create();

const uniqueName = (prefix: string): string =>
  `${prefix}_${uuid.create().replaceAll("-", "_")}`;

/** @returns a connected client that can retrieve only the objects. */
const createReader = async (
  objects: resource.ID[],
  actions: TestPolicy["actions"] = [],
): Promise<Synnax> => {
  const reader = await createTestClientWithPolicy(client, {
    name: "test",
    objects,
    actions: ["retrieve", ...actions],
  });
  await reader.connect();
  return reader;
};

/** A type of link: how to make a record, and how a node holds a link to one. */
interface LinkSpec {
  noun: string;
  /** Whether a record must be in a project. */
  projectOnly?: boolean;
  /** Whether the Core refuses a link to a deleted record. */
  strong?: boolean;
  create: (
    project?: project.Key,
  ) => Promise<{ key: channel.Key | string; name: string }>;
  delete: (key: never) => Promise<void>;
  /** @returns the config of a node that links to the record. */
  link: (key: never) => z.input<typeof schematic.nodeConfigZ>;
  /** @returns the config of the node when it lost the link. */
  lost: (key: never) => z.input<typeof schematic.nodeConfigZ>;
}

const LINKS: LinkSpec[] = [
  {
    noun: "channel",
    create: async (project) =>
      await client.channels.create({
        name: uniqueName("channel"),
        dataType: DataType.UINT8,
        virtual: true,
        project,
      }),
    delete: async (key) => await client.channels.delete(key),
    link: (key) => ({ variant: "readout", channel: key }),
    lost: () => ({ variant: "readout" }),
  },
  {
    noun: "enumeration",
    strong: true,
    create: async (project) =>
      await client.enumerations.create({
        name: uniqueName("enumeration"),
        entries: [],
        project,
      }),
    delete: async (key) => await client.enumerations.delete(key),
    link: (key) => ({ variant: "readout", enumeration: key }),
    lost: () => ({ variant: "readout" }),
  },
  {
    noun: "custom symbol",
    strong: true,
    create: async (project) =>
      await client.schematics.symbols.create({
        name: uniqueName("symbol"),
        data: { drawing: { type: "svg", markup: "<svg></svg>" }, handles: [] },
        project,
      }),
    delete: async (key) => await client.schematics.symbols.delete(key),
    link: (key) => ({ variant: "symbol", spec: { type: "custom", key } }),
    lost: (key) => ({ variant: "symbol", spec: { type: "missing", key } }),
  },
  ...schematic.PAGE_TYPES.map((type): LinkSpec => {
    const pages = {
      schematic: client.schematics,
      lineplot: client.linePlots,
      log: client.logs,
      table: client.tables,
    }[type];
    return {
      noun: "page",
      projectOnly: true,
      create: async (project) =>
        await (pages.create as typeof client.schematics.create)({
          name: uniqueName(type),
          project,
        }),
      delete: async (key) => await pages.delete(key),
      link: (key) => ({ variant: "off_page_reference", page: { type, key } }),
      lost: () => ({ variant: "off_page_reference", page: { type, key: "" } }),
    };
  }),
];

const createUnnamed = async (project: project.Key): Promise<channel.Channel> =>
  await client.channels.create({
    handle: uniqueName("unnamed"),
    dataType: DataType.UINT8,
    virtual: true,
    project,
  });

describe("references", () => {
  let project: project.Key;
  let elsewhere: project.Key;
  let clusterKey: string;

  beforeAll(async () => {
    ({ clusterKey } = (await client.connect()).details);
    const projects = await client.projects.create([
      { name: uniqueName("project") },
      { name: uniqueName("elsewhere") },
    ]);
    project = mustAt(projects, 0).key;
    elsewhere = mustAt(projects, 1).key;
  });

  // Pastes the nodes, and creates a schematic of the project with the result.
  const paste = async (
    nodes: schematic.Node[],
    carried: Partial<reference.Carried> = { clusterKey },
  ): Promise<reference.Pasted<schematic.Node[]>> => {
    const pasted = await client.references.paste({
      schema: nodesZ,
      value: nodes,
      project,
      carried,
    });
    const { nodes: stored } = await client.schematics.create({
      name: uniqueName("target"),
      project,
      nodes: pasted.value,
    });
    expect(stored).toEqual(pasted.value);
    return pasted;
  };

  describe.each(LINKS)("$noun", (spec) => {
    const { noun, create, delete: remove, link, lost, strong, projectOnly } = spec;

    it("should keep a link to a record of the project", async () => {
      const { key } = await create(project);
      const nodes = [nodeOf(link(key as never))];
      expect(await paste(nodes)).toEqual({ value: nodes, leftOut: [] });
    });

    it.skipIf(projectOnly)("should keep a link to a global record", async () => {
      const { key } = await create();
      const nodes = [nodeOf(link(key as never))];
      expect(await paste(nodes)).toEqual({ value: nodes, leftOut: [] });
    });

    it("should keep a link to a deleted record if the Core accepts it", async () => {
      const { key } = await create(project);
      await remove(key as never);
      const config = strong ? lost(key as never) : link(key as never);
      expect(await paste([nodeOf(link(key as never))])).toEqual({
        value: [nodeOf(config)],
        leftOut: [],
      });
    });

    it("should leave out a link to a record of another project", async () => {
      const { key, name } = await create(elsewhere);
      expect(await paste([nodeOf(link(key as never))])).toEqual({
        value: [nodeOf(lost(key as never))],
        leftOut: [{ noun, name }],
      });
    });

    describe("that the person cannot read", () => {
      let reader: Synnax;

      beforeAll(async () => {
        reader = await createReader([]);
      });

      const pasteAs = async (key: channel.Key | string, clusterKey: string) =>
        await reader.references.paste({
          schema: nodesZ,
          value: [nodeOf(link(key as never))],
          project,
          carried: { clusterKey, names: { [key]: "hidden" } },
        });

      it("should keep the link", async () => {
        const { key } = await create(project);
        expect(await pasteAs(key, clusterKey)).toEqual({
          value: [nodeOf(link(key as never))],
          leftOut: [],
        });
      });

      it("should leave out the link of another cluster", async () => {
        const { key } = await create(project);
        expect(await pasteAs(key, OTHER_CLUSTER)).toEqual({
          value: [nodeOf(lost(key as never))],
          leftOut: [{ noun, name: "hidden" }],
        });
      });
    });

    describe("of another cluster", () => {
      it("should leave out the link, with the name that the copy carries", async () => {
        const { key } = await create(project);
        await remove(key as never);
        const carried = { clusterKey: OTHER_CLUSTER, names: { [key]: "elsewhere" } };
        expect(await paste([nodeOf(link(key as never))], carried)).toEqual({
          value: [nodeOf(lost(key as never))],
          leftOut: [{ noun, name: "elsewhere" }],
        });
      });

      it("should keep the link only if the key names the same record here", async () => {
        const { key } = await create(project);
        const nodes = [nodeOf(link(key as never))];
        const pasted = await paste(nodes, { clusterKey: OTHER_CLUSTER });
        expect(pasted).toEqual(
          noun === "channel"
            ? { value: [nodeOf(lost(key as never))], leftOut: [{ noun }] }
            : { value: nodes, leftOut: [] },
        );
      });
    });
  });

  describe("places", () => {
    let link: channel.Key;
    let symbol: schematic.symbol.Key;

    beforeAll(async () => {
      link = (await mustAt(LINKS, 0).create(elsewhere)).key as channel.Key;
      symbol = (await mustAt(LINKS, 2).create(elsewhere)).key as string;
    });

    it("should name a channel with no name by its handle", async () => {
      const { key, handle } = await createUnnamed(elsewhere);
      const { leftOut } = await paste([nodeOf({ variant: "readout", channel: key })]);
      expect(leftOut).toEqual([{ noun: "channel", name: handle }]);
    });

    it("should take out only the command that writes to the channel", async () => {
      const kept = (await mustAt(LINKS, 0).create(project)).key as channel.Key;
      const stop = { key: "stop", channel: kept };
      const nodeWith = (commands: schematic.CommandBinding[]) =>
        nodeOf({ variant: "symbol", spec: { type: "missing", key: "pump" }, commands });
      const { value, leftOut } = await paste([
        nodeWith([{ key: "start", channel: link }, stop]),
      ]);
      expect(value).toEqual([nodeWith([stop])]);
      expect(leftOut).toHaveLength(1);
    });

    it("should keep a state without the channels of its source", async () => {
      const nodeWith = (source: schematic.ChannelSource) =>
        nodeOf({
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          states: [{ key: "active", source }],
        });
      const { value, leftOut } = await paste([
        nodeWith({ type: "channel", key: link, command: link }),
      ]);
      expect(value).toEqual([nodeWith({ type: "channel" })]);
      expect(leftOut).toHaveLength(1);
    });

    it("should keep a group box whose wall draws the symbol", async () => {
      const box = (outline: schematic.symbol.Ref) =>
        nodeOf({
          variant: "group_box",
          wall: { kind: "sealed", outline, dimensions: { width: 100, height: 100 } },
        });
      const { value } = await paste([box({ type: "custom", key: symbol })]);
      expect(value).toEqual([box({ type: "missing", key: symbol })]);
    });

    it("should take out only the sparkline channel of another project", async () => {
      const { key } = await mustAt(LINKS, 0).create(project);
      const cell = (channels: channel.Key[]) =>
        table.cellConfigZ.parse({ variant: "readout", sparkline: { channels } });
      const pasted = await client.references.paste({
        schema: table.cellConfigZ,
        value: cell([link, key as channel.Key]),
        project,
        carried: { clusterKey },
      });
      expect(pasted.value).toEqual(cell([key as channel.Key]));
      expect(pasted.leftOut).toHaveLength(1);
    });

    it("should keep a line without the channels of its flow", async () => {
      const edgeWith = (source: schematic.ChannelSource) =>
        schematic.edgeZ.parse({
          key: "line",
          source: { node: "a", param: "right" },
          target: { node: "b", param: "left" },
          config: { variant: "pipe", states: [{ key: "active", source }] },
        });
      const { value, leftOut } = await client.references.paste({
        schema: schematic.edgeZ,
        value: edgeWith({ type: "channel", key: link, command: link }),
        project,
        carried: { clusterKey },
      });
      expect(value).toEqual(edgeWith({ type: "channel" }));
      expect(leftOut).toHaveLength(1);
    });

    // The schema of the channel is a clone of the schema of a channel key.
    it("should find a channel whose field has a check of its own", async () => {
      const { value, leftOut } = await client.references.paste({
        schema: log.channelEntryZ.array(),
        value: [{ channel: link }],
        project,
        carried: { clusterKey },
      });
      expect(value).toEqual([]);
      expect(leftOut).toHaveLength(1);
    });

    it("should leave out one record and keep another that the person cannot read", async () => {
      const hidden = (await mustAt(LINKS, 0).create(project)).key as channel.Key;
      const reader = await createReader([channel.resourceID(link)]);
      const [gone, kept] = [link, hidden].map((channel) =>
        nodeOf({ variant: "readout", channel }),
      );
      const { value, leftOut } = await reader.references.paste({
        schema: nodesZ,
        value: [gone, kept],
        project,
        carried: { clusterKey },
      });
      expect(value).toEqual([nodeOf({ variant: "readout" }), kept]);
      expect(leftOut).toHaveLength(1);
    });

    it("should let a person paste inside a schematic whose channel they cannot read", async () => {
      const hidden = (await mustAt(LINKS, 0).create(project)).key as channel.Key;
      const node = nodeOf({ variant: "readout", channel: hidden });
      const { key } = await client.schematics.create({
        name: uniqueName("source"),
        project,
        nodes: [node],
      });
      const editor = await createReader([schematic.resourceID(key)], ["update"]);
      await editor.schematics.retrieve(key);
      const { value } = await editor.references.paste({
        schema: schematic.nodeZ,
        value: { ...node, key: "pasted" },
        project,
        carried: { clusterKey },
      });
      await editor.schematics.dispatch(key, [schematic.setNode({ node: value })]);
      const { nodes } = await createTestClient().schematics.retrieve(key);
      expect(nodes).toEqual([node, { ...node, key: "pasted" }]);
    });

    it("should report each record one time", async () => {
      const readout = nodeOf({ variant: "readout", channel: link });
      const custom = nodeOf({
        variant: "symbol",
        spec: { type: "custom", key: symbol },
      });
      const nodes = [custom, readout, readout, custom].map((n, i) => ({
        ...n,
        key: `node-${i}`,
      }));
      const { value, leftOut } = await paste(nodes);
      expect(value).toHaveLength(4);
      expect(leftOut.map(({ noun }) => noun)).toEqual(["custom symbol", "channel"]);
    });
  });

  describe("cluster", () => {
    it.each([
      { name: "names no cluster", carried: {} },
      { name: "comes from a client that never connected", carried: { clusterKey: "" } },
    ])("should leave out a channel when the copy $name", async ({ carried }) => {
      const { key } = await mustAt(LINKS, 0).create(project);
      const node = nodeOf({ variant: "readout", channel: key as channel.Key });
      const { value, leftOut } = await paste([node], carried);
      expect(value).toEqual([nodeOf({ variant: "readout" })]);
      expect(leftOut).toEqual([{ noun: "channel" }]);
    });
  });

  describe("copy", () => {
    it("should carry the cluster, and the names of the records", async () => {
      const [a, b] = [
        await mustAt(LINKS, 0).create(project),
        await mustAt(LINKS, 1).create(project),
      ];
      const nodes = [
        nodeOf({
          variant: "readout",
          channel: a.key as channel.Key,
          enumeration: b.key as string,
        }),
      ];
      expect(client.references.copy(nodesZ, nodes)).toEqual({
        clusterKey,
        inlines: client.references.inlinesIn(nodes),
        names: { [a.key]: a.name, [b.key]: b.name },
      });
    });

    it("should carry the handle of a channel with no name", async () => {
      const { key, handle } = await createUnnamed(project);
      const nodes = [nodeOf({ variant: "readout", channel: key })];
      expect(client.references.copy(nodesZ, nodes).names).toEqual({ [key]: handle });
    });

    it("should leave out the name of a record that the client does not hold", () => {
      const nodes = [nodeOf({ variant: "readout", enumeration: uuid.create() })];
      expect(client.references.copy(nodesZ, nodes).names).toEqual({});
    });
  });

  it("should refuse items that the schema cannot read", async () => {
    const value = [
      { key: "node", position: { x: 0, y: 0 }, config: { variant: "no" } },
    ];
    const carried = { clusterKey };
    await expect(
      client.references.paste({ schema: nodesZ, value, project, carried }),
    ).rejects.toThrow(z.ZodError);
  });

  it("should fail when a request for the records fails", async () => {
    const { key } = await mustAt(LINKS, 1).create(project);
    const failing = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (ctx.target.endsWith("/enumeration/retrieve"))
            throw new Error("no answer");
          return await next(ctx);
        },
      ],
    });
    const value = [nodeOf({ variant: "readout", enumeration: key as string })];
    const carried = { clusterKey };
    await expect(
      failing.references.paste({ schema: nodesZ, value, project, carried }),
    ).rejects.toThrow("no answer");
  });
});
