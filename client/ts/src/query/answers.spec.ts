// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type FileTransport,
  type UnaryClient,
  WebSocketClient,
} from "@synnaxlabs/freighter";
import { binary, control, DataType, record, Series, url } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { arc } from "@/arc";
import { batch } from "@/batch";
import { certificate } from "@/certificate";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { git } from "@/git";
import { group } from "@/group";
import { project } from "@/project";
import type { query } from "@/query";
import { schematic } from "@/schematic";
import { secret } from "@/secret";
import {
  createStreamedCache,
  expectDeleted,
  expectLive,
  testCoreAddress,
} from "@/testutil";

const KEY = "4e2b9d71-0c3a-4f58-8d6e-7a1b2c3d4e5f";
const OTHER_KEY = "5c2b3a4e-0f7d-4f5e-9a51-1d2a3b4c5d6e";
const BYTES = new Uint8Array([1]);

interface Transports {
  unary: UnaryClient;
  file: FileTransport;
  cache: query.Cache;
  batch: batch.Client;
}

interface Opened {
  create: (options?: { retrieveIfNameExists?: boolean }) => Promise<unknown>;
  getCached: () => query.Cached<object> | undefined;
}

interface Case {
  /** The field that holds the record in a create action. */
  field: string;
  records: string;
  channels: { action: string; delete: string };
  /** The record as the Core stores and answers it. */
  record: object;
  /** The key of the record. Defaults to KEY. */
  key?: string | number;
  /** The field that another client changes. Defaults to the name. */
  edited?: string;
  /** The answer of the create. Defaults to the record in a list. */
  answer?: object;
  open: (transports: Transports) => Opened;
}

const createGroups = ({ unary, cache, batch }: Transports) =>
  new group.Client({
    unary,
    cache,
    batch,
    setGroup: record.map(group.MEMBER_RULES, () => () => []),
  });

const GROUP = { key: KEY, handle: "", name: "created", scope: "schematic_symbol" };
const GROUP_CHANNELS = {
  action: group.ACTION_CHANNEL_NAME,
  delete: group.DELETE_CHANNEL_NAME,
};

const CERTIFICATE = {
  key: KEY,
  handle: "",
  name: "created",
  source: "file" as const,
  rack: 1,
  path: "/etc/ssl/rig.pem",
};

const REMOTE = {
  key: KEY,
  url: "https://127.0.0.1:9/fridge/rig.git",
  branch: "main",
  folder: "",
  auth: { type: "token" as const, username: "rig", token: OTHER_KEY },
};

const CHANNEL_KEY = channel.keyZ.parse((1 << 20) | 7);
const CHANNEL: channel.Payload = {
  key: CHANNEL_KEY,
  name: "created",
  leaseholder: 1,
  dataType: DataType.FLOAT32,
  virtual: true,
  builtin: false,
  calculated: false,
  concurrency: control.Concurrency.exclusive,
  description: "",
  unit: "",
  unitKey: channel.UNLABELED_UNIT,
};

const createChannels = (transports: Transports) => {
  const { unary, file, cache, batch } = transports;
  const endpoint = new url.URL(testCoreAddress());
  return new channel.Client({
    framer: new framer.Client({
      stream: new WebSocketClient({ endpoint, codec: binary.JSON_CODEC }),
      unary,
      file,
      retrieveChannels: async () => [],
      retrieveTopLevel: async () => [],
      lookUpProject: async () => "",
    }),
    unary,
    writer: new channel.Writer(unary),
    cache,
    batch,
    groups: createGroups(transports),
    projects: new project.Client({ unary, file, cache }),
    node: () => 1,
  });
};

const CASES: Record<string, Case> = {
  "a group create": {
    field: "group",
    records: "groups",
    channels: GROUP_CHANNELS,
    record: GROUP,
    open: (transports) => {
      const groups = createGroups(transports);
      return {
        create: async () =>
          await groups.create({ key: KEY, name: "created", scope: "schematic_symbol" }),
        getCached: () => groups.watch(KEY).getCached(),
      };
    },
  },
  "a group create in a batch": {
    field: "group",
    records: "groups",
    channels: GROUP_CHANNELS,
    record: GROUP,
    answer: { responses: [{ groups: [GROUP] }] },
    open: (transports) => {
      const groups = createGroups(transports);
      return {
        create: async () =>
          await transports.batch.send([
            groups.createRequest({
              key: KEY,
              name: "created",
              scope: "schematic_symbol",
            }),
          ]),
        getCached: () => groups.watch(KEY).getCached(),
      };
    },
  },
  "a symbol group import": {
    field: "group",
    records: "groups",
    channels: GROUP_CHANNELS,
    record: GROUP,
    answer: { group: GROUP },
    open: (transports) => {
      const groups = createGroups(transports);
      const symbols = new schematic.symbol.Client({
        ...transports,
        groupStore: groups.store,
      });
      return {
        create: async () => await symbols.importGroup(BYTES),
        getCached: () => groups.watch(KEY).getCached(),
      };
    },
  },
  "a project import": {
    field: "project",
    records: "projects",
    channels: {
      action: project.ACTION_CHANNEL_NAME,
      delete: project.DELETE_CHANNEL_NAME,
    },
    record: { key: KEY, handle: "", name: "created" },
    answer: { project: { key: KEY, handle: "", name: "created" } },
    open: (transports) => {
      const projects = new project.Client(transports);
      return {
        create: async () => await projects.import(BYTES, { filename: "a.zip" }),
        getCached: () => projects.watch(KEY).getCached(),
      };
    },
  },
  "a secret create": {
    field: "secret",
    records: "secrets",
    channels: {
      action: secret.ACTION_CHANNEL_NAME,
      delete: secret.DELETE_CHANNEL_NAME,
    },
    record: { key: KEY, handle: "", name: "created", source: "stored", updated: 0 },
    open: (transports) => {
      const secrets = new secret.Client(transports);
      return {
        create: async () =>
          await secrets.create({ name: "created", source: "stored", value: "v" }),
        getCached: () => secrets.watch(KEY).getCached(),
      };
    },
  },
  "an Arc folder create": {
    field: "folder",
    records: "folders",
    channels: {
      action: arc.folder.ACTION_CHANNEL_NAME,
      delete: arc.folder.DELETE_CHANNEL_NAME,
    },
    record: { key: KEY, handle: "", name: "created", parent: OTHER_KEY },
    open: (transports) => {
      const folders = new arc.folder.Client({
        ...transports,
        arcs: transports.cache.createTable({ name: "Arcs" }),
      });
      return {
        create: async () =>
          await folders.create({ key: KEY, name: "created", parent: OTHER_KEY }),
        getCached: () => folders.watch(KEY).getCached(),
      };
    },
  },
  "a certificate create": {
    field: "certificate",
    records: "certificates",
    channels: {
      action: certificate.ACTION_CHANNEL_NAME,
      delete: certificate.DELETE_CHANNEL_NAME,
    },
    record: CERTIFICATE,
    open: (transports) => {
      const certificates = new certificate.Client(transports);
      return {
        create: async () => await certificates.create(CERTIFICATE),
        getCached: () => certificates.watch(KEY).getCached(),
      };
    },
  },
  "a Git remote create": {
    field: "remote",
    records: "remotes",
    channels: {
      action: git.remote.ACTION_CHANNEL_NAME,
      delete: git.remote.DELETE_CHANNEL_NAME,
    },
    record: REMOTE,
    edited: "branch",
    open: (transports) => {
      const remotes = new git.remote.Client(transports);
      return {
        create: async () => await remotes.create(REMOTE),
        getCached: () => remotes.watch(KEY).getCached(),
      };
    },
  },
  "a channel create": {
    field: "channel",
    records: "channels",
    channels: {
      action: channel.ACTION_CHANNEL_NAME,
      delete: channel.DELETE_CHANNEL_NAME,
    },
    record: {
      key: CHANNEL_KEY,
      name: "created",
      dataType: "float32",
      virtual: true,
      description: "",
      unit: 0,
      units: {},
    },
    key: CHANNEL_KEY,
    edited: "description",
    answer: { channels: [CHANNEL] },
    open: (transports) => {
      const channels = createChannels(transports);
      return {
        create: async (options) =>
          await channels.create(
            { name: "created", dataType: "float32", virtual: true },
            options,
          ),
        getCached: () => channels.watch(CHANNEL_KEY).getCached(),
      };
    },
  },
};

/**
 * Opens the case on a Core that streams the frames before it answers the create, and
 * that answers each retrieve with retrieved.
 */
const openCase = async (
  { records, record, answer = { [records]: [record] }, open }: Case,
  frames: framer.Frame[],
  retrieved: object = { [records]: [], seq: 0 },
): Promise<Opened> => {
  const { cache, push } = createStreamedCache();
  const respond = async (target: string, resZ: z.ZodType) => {
    if (target.endsWith("/retrieve")) return resZ.parse(retrieved);
    for (const frame of frames) await push(frame);
    return resZ.parse(answer);
  };
  const unary = {
    use: () => {},
    send: async (target: string, _: unknown, __: unknown, resZ: z.ZodType) =>
      await respond(target, resZ),
  } as unknown as UnaryClient;
  const file = {
    upload: async (target: string, _: unknown, __: unknown, resZ: z.ZodType) =>
      await respond(target, resZ),
  } as unknown as FileTransport;
  const opened = open({ unary, file, cache, batch: new batch.Client(unary) });
  await cache.ensureStreaming();
  return opened;
};

const actionsFrame = (
  { channels, key = KEY }: Case,
  seq: number,
  action: object,
): framer.Frame =>
  new framer.Frame({
    [channels.action]: new Series([
      { key, dispatchKey: `dispatch-${seq}`, seq, actions: [action] },
    ]),
  });

const echoOf = (c: Case): framer.Frame =>
  actionsFrame(c, 1, { type: "create", create: { [c.field]: c.record } });

describe("an answer that comes after later changes of its record", () => {
  describe.each(Object.entries(CASES))("of %s", (_, c) => {
    const { edited = "name", key = KEY } = c;

    it("should keep a change that streamed in before it", async () => {
      const set = { path: [edited], value: "changed" };
      const { create, getCached } = await openCase(c, [
        echoOf(c),
        actionsFrame(c, 2, { type: "set", set }),
      ]);
      await create();
      expect(expectLive(getCached())).toHaveProperty(edited, "changed");
    });

    it("should keep a delete that streamed in before it", async () => {
      const keys =
        typeof key === "number"
          ? new Series({ data: new Uint32Array([key]) })
          : new Series([key]);
      const { create, getCached } = await openCase(c, [
        echoOf(c),
        new framer.Frame({ [c.channels.delete]: keys }),
      ]);
      await create();
      expectDeleted(getCached());
    });

    it("should be cached when nothing streamed in before it", async () => {
      const { create, getCached } = await openCase(c, []);
      await create();
      expect(expectLive(getCached())).toHaveProperty(edited);
    });
  });

  it("should read an existing channel again whose unit changed before it", async () => {
    const c = CASES["a channel create"];
    const { create, getCached } = await openCase(
      c,
      [actionsFrame(c, 2, { type: "set_unit", setUnit: { unit: "psi" } })],
      { channels: [{ ...CHANNEL, unit: "psi" }], seq: 2 },
    );
    await create({ retrieveIfNameExists: true });
    await expect.poll(getCached).toHaveProperty("unit", "psi");
  });
});
