// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient, type UnaryClient, WebSocketClient } from "@synnaxlabs/freighter";
import { binary, observe, record, Series, TimeSpan, url } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { batch } from "@/batch";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import { inspector } from "@/inspector";
import { binding } from "@/inspector/binding";
import { project } from "@/project";
import { query } from "@/query";
import { resource } from "@/resource";
import { PushStreamer } from "@/testutil";

const task: channel.Use = {
  id: { type: "task", key: "8" },
  direction: "read",
  points: [],
};
const holder = resource.resourceZ.parse({ id: task.id, name: "Pump" });
const createVisit = () => {
  const links = new observe.Observer<void>();
  const changes = new observe.Observer<string[]>();
  const closing = new AbortController();
  let stream = new PushStreamer();
  let missed: (() => void) | undefined;
  const onError = vi.fn();
  const cache = new query.Cache({
    onError,
    openStreamer: async (config) => {
      if (typeof config === "object" && "onMissed" in config) missed = config.onMissed;
      return (stream = new PushStreamer());
    },
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
  });
  const read = vi.fn<ReturnType<inspector.Config["bind"]>["read"]>(async () => ({
    key: 1,
    uses: [task],
  }));
  const names = vi.fn<inspector.Config["resources"]["read"]>(async () => [holder]);
  const config: inspector.Config = {
    cache,
    cacheEnabled: true,
    closing: closing.signal,
    bind: (_, notify) => ({ read, close: links.onChange(notify) }),
    resources: { changes, read: names },
    calculation: async () => undefined,
    output: async () => undefined,
  };
  onTestFinished(async () => {
    closing.abort();
    await cache.close();
  });
  const notify = vi.fn();
  return {
    config,
    onError,
    read,
    names,
    changes,
    closing,
    links,
    notify,
    push: (frame: framer.Frame) => stream.push(frame),
    miss: () => missed!(),
    drop: () => stream.drop(),
    visit: () => inspector.createTools(config).inspectChannel(1, notify),
  };
};

describe("Channel inspection", () => {
  it("explains how to inspect a channel when the client cache is disabled", async () => {
    const { config, notify, read, names } = createVisit();
    const cache = new query.Cache({ openStreamer: null });
    onTestFinished(async () => await cache.close());
    const tools = inspector.createTools({ ...config, cache, cacheEnabled: false });
    const h = tools.inspectChannel(1, notify);
    await expect.poll(() => h.current).toBeInstanceOf(Error);
    const message = "Enable the client cache to inspect channel uses.";
    expect(h.current).toMatchObject({ message });
    expect(await h.refresh()).toBeUndefined();
    expect(await h.refresh(task)).toBeUndefined();
    expect(h.current).toMatchObject({ message });
    expect(read).not.toHaveBeenCalled();
    expect(names).not.toHaveBeenCalled();
    h.close();
    expect(h.current).toBeUndefined();
  });

  it("reads both parts on open and replaces even an equal answer on refresh", async () => {
    const { visit, names, read } = createVisit();
    const h = visit();
    await expect
      .poll(() => h.current)
      .toMatchObject({
        variant: "used",
        rows: [{ resource: holder, direction: "read" }],
      });
    const first = h.current;
    const refreshed = h.refresh();
    expect(h.current).toBeUndefined();
    expect(await refreshed).toEqual(first);
    expect(h.current).not.toBe(first);
    expect(names.mock.calls).toEqual([[[task.id]], [[task.id]]]);
    expect(read.mock.calls).toEqual([[true], [true]]);
  });

  it("requires a fresh negative match after a positive miss", async () => {
    const { visit, read, names } = createVisit();
    read.mockResolvedValueOnce(undefined).mockResolvedValueOnce({ key: 1 });
    const h = visit();
    await expect.poll(() => h.current).toMatchObject({ variant: "unused" });
    read.mockResolvedValue(undefined);
    expect((await h.refresh())?.variant).toBe("unavailable");
    read.mockResolvedValue({ key: 1, uses: [] });
    expect((await h.refresh())?.variant).toBe("hidden");
    expect(read.mock.calls).toEqual([[true], [false], [true], [false], [true]]);
    expect(names).not.toHaveBeenCalled();
  });

  it.each(["link", "holder"])(
    "ignores a late name after a %s change",
    async (event) => {
      const { visit, links, names, notify, changes } = createVisit();
      const h = visit();
      await expect.poll(() => h.current).toBeDefined();
      const held = Promise.withResolvers<resource.Resource[]>();
      names.mockReturnValueOnce(held.promise);
      const pending = h.refresh(task);
      await expect.poll(() => names.mock.calls.length).toBe(2);
      if (event === "link") links.notify();
      else changes.notify([holder.key]);
      await expect.poll(() => h.current).toBeDefined();
      const next = h.current;
      held.resolve([]);
      expect(await pending).toBeUndefined();
      expect(h.current).toBe(next);
      const observe = vi.fn();
      notify.mockImplementationOnce(() => observe(h.current));
      links.notify();
      expect(observe).toHaveBeenCalledWith(undefined);
      expect(h.current).toBeUndefined();
    },
  );

  it("reports observer errors without losing a refresh", async () => {
    const { visit, onError, notify } = createVisit();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const error = new Error("observer failed");
    notify.mockImplementationOnce(() => {
      throw error;
    });
    expect((await h.refresh())?.variant).toBe("used");
    expect(onError).toHaveBeenCalledWith(expect.objectContaining({ cause: error }));
  });

  it("does not read the negative branch after supersession", async () => {
    const { visit, read, links } = createVisit();
    const old = Promise.withResolvers<undefined>();
    read.mockReturnValueOnce(old.promise);
    const h = visit();
    await expect.poll(() => read.mock.calls.length).toBe(1);
    links.notify();
    await expect.poll(() => h.current).toMatchObject({ variant: "used" });
    old.resolve(undefined);
    await h.refresh();
    expect(read.mock.calls.every(([used]) => used)).toBe(true);
  });

  it("distinguishes missing data and errors from an empty list", async () => {
    const { visit, read, names } = createVisit();
    read.mockResolvedValueOnce({ key: 1 });
    const h = visit();
    await expect.poll(() => h.current).toBeInstanceOf(Error);
    expect(read).toHaveBeenCalledTimes(1);
    const failure = new Error("failed");
    names.mockRejectedValueOnce(failure);
    expect(await h.refresh()).toBeUndefined();
    expect(h.current).toBe(failure);
    names.mockResolvedValueOnce([]);
    expect((await h.refresh())?.variant).toBe("unresolved");
    expect((await h.refresh())?.variant).toBe("used");
  });

  it("matches full IDs, keeps directions and follows an omitted name", async () => {
    const { visit, names, read, changes } = createVisit();
    const other = resource.resourceZ.parse({ id: "label:8", name: "Label" });
    read.mockResolvedValue({
      key: 1,
      uses: [
        task,
        { ...task, direction: "write" },
        { id: other.id, direction: "read", points: [] },
      ],
    });
    const h = visit();
    await expect
      .poll(() => h.current)
      .toMatchObject({
        rows: [
          { resource: holder, direction: "read" },
          { resource: holder, direction: "write" },
        ],
      });
    expect(names.mock.calls).toEqual([[[task.id, other.id]]]);
    names.mockResolvedValue([other, holder]);
    changes.notify(["label:8"]);
    expect(h.current).toBeUndefined();
    await expect
      .poll(() => h.current)
      .toMatchObject({
        rows: [
          { resource: holder, direction: "read" },
          { resource: holder, direction: "write" },
          { resource: other, direction: "read" },
        ],
      });
  });

  it("observes misses at a live epoch and detaches on close", async () => {
    const { visit, miss, config, changes, links, read, names } = createVisit();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const epoch = config.cache.epoch;
    miss();
    expect(h.current).toBeUndefined();
    await expect.poll(() => h.current).toBeDefined();
    expect(config.cache.epoch).toBe(epoch);
    expect(names).toHaveBeenCalledTimes(2);
    h.close();
    links.notify();
    changes.notify(["task:8"]);
    miss();
    expect(await h.refresh()).toBeUndefined();
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("revokes on stream loss and reads again on reconnect", async () => {
    const { visit, drop, config, names } = createVisit();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const first = h.current;
    const down = Promise.withResolvers<void>();
    config.cache.onStreamDown(() => {
      expect(h.current).toBeUndefined();
      down.resolve();
    });
    drop();
    await down.promise;
    await expect.poll(() => h.current).toEqual(first);
    expect(h.current).not.toBe(first);
    expect(names).toHaveBeenCalledTimes(2);
  });

  it("rejects the old visit after returning to the same key on another client", async () => {
    const a = createVisit(),
      b = createVisit();
    const h = a.visit();
    await expect.poll(() => h.current).toBeDefined();
    const held = Promise.withResolvers<resource.Resource[]>();
    a.names.mockReturnValueOnce(held.promise);
    const old = h.refresh(task);
    await expect.poll(() => a.names.mock.calls.length).toBe(2);
    h.close();
    const second = b.visit();
    await expect.poll(() => second.current).toBeDefined();
    b.closing.abort();
    const next = a.visit();
    await expect.poll(() => next.current).toBeDefined();
    const accepted = next.current;
    held.reject(new Error("obsolete"));
    expect(await old).toBeUndefined();
    expect(h.current).toBeUndefined();
    expect(second.current).toBeUndefined();
    expect(next.current).toBe(accepted);
  });

  it("rechecks the calculation UUID, output and direction", async () => {
    const { config, visit, read, names, changes } = createVisit();
    const key = "c04366eb-53fd-408f-91d1-1fb2d445197c";
    const use: channel.Use = {
      id: { key, type: "calculation" },
      direction: "read",
      points: [],
    };
    const item = resource.resourceZ.parse({ id: use.id, name: "Flow" });
    read.mockResolvedValue({ key: 1, uses: [use] });
    names.mockResolvedValue([item]);
    const owner = vi.fn(async () => ({ key, output: 12 }));
    config.calculation = owner;
    const output = vi.fn(async () => ({ key: 12, calculation: key }));
    config.output = output;
    const h = visit();
    await expect.poll(() => h.current).toMatchObject({ variant: "used" });
    expect((await h.refresh({ ...use, direction: "write" }))?.output).toBeUndefined();
    expect(owner).not.toHaveBeenCalled();
    owner.mockResolvedValueOnce({ key, output: 0 });
    expect((await h.refresh(use))?.output).toBeUndefined();
    expect(output).not.toHaveBeenCalled();
    output.mockResolvedValueOnce({ key: 12, calculation: "other" });
    expect((await h.refresh(use))?.output).toBeUndefined();
    names.mockResolvedValue([{ ...item, name: "Rate" }]);
    const result = await h.refresh(use);
    expect(result?.rows[0]?.resource.name).toBe("Rate");
    expect(result?.output).toBe(12);
    expect(h.current).toBe(result);
    changes.notify(["channel:12"]);
    expect(h.current).toBeUndefined();
  });

  it("accepts a refresh that starts during the first stream open", async () => {
    const { visit, read } = createVisit();
    const h = visit();
    const result = await h.refresh(task);
    expect(result?.variant).toBe("used");
    expect(h.current).toBe(result);
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("revokes before an output read finishes and follows writes on this key only", async () => {
    const { visit, read, config, names, links } = createVisit();
    const key = "6b65eb62-65b6-4301-85b0-74d466fe6266";
    const use: channel.Use = {
      id: { type: "calculation", key },
      direction: "write",
      points: [],
    };
    names.mockResolvedValue([resource.resourceZ.parse({ id: use.id, name: "Writer" })]);
    read.mockResolvedValue({ key: 1, uses: [use] });
    const owner = vi.fn(async () => ({ key, output: 1 }));
    owner.mockResolvedValueOnce({ key, output: 2 });
    config.calculation = owner;
    const pending = vi.fn(async (n: number) => ({ key: n, calculation: key }));
    config.output = pending;
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    expect((await h.refresh(use))?.output).toBeUndefined();
    expect(pending).not.toHaveBeenCalled();
    const old = Promise.withResolvers<{ key: number; calculation: string }>();
    pending.mockReturnValueOnce(old.promise);
    const obsolete = h.refresh(use);
    await expect.poll(() => pending.mock.calls.length).toBe(1);
    links.notify();
    old.resolve({ key: 1, calculation: key });
    expect(await obsolete).toBeUndefined();
    expect((await h.refresh(use))?.output).toBe(1);
  });

  it("does not restore the earlier answer when a new read fails", async () => {
    const { visit, names } = createVisit();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const held = Promise.withResolvers<resource.Resource[]>();
    names.mockReturnValueOnce(held.promise);
    const earlier = h.refresh();
    await expect.poll(() => names.mock.calls.length).toBe(2);
    const error = new Error("newer");
    names.mockRejectedValueOnce(error);
    expect(await h.refresh()).toBeUndefined();
    held.resolve([holder]);
    expect(await earlier).toBeUndefined();
    expect(h.current).toBe(error);
  });
});

describe("Resource changes during inspection", () => {
  const createResources = () => {
    const state = createVisit();
    const channels = Object.fromEntries(
      resource.TYPES.map((type) => [type, null]),
    ) as resource.ClientConfig["channels"];
    channels.task = { set: "task_action", delete: "task_delete" };
    channels.channel = { set: "channel_action", delete: "channel_delete" };
    let records = [holder];
    const requests: unknown[] = [];
    const unary: UnaryClient = {
      use() {},
      send: async (route, req, _schema, res) => {
        expect(route).toBe("/resource/retrieve");
        requests.push(req);
        return res.parse({ resources: records });
      },
    };
    const client = new resource.Client({ cache: state.config.cache, channels, unary });
    state.config.resources = client[binding.resources];
    return {
      ...state,
      client,
      requests,
      set: (value: resource.Resource[]) => {
        records = value;
      },
    };
  };

  it("reads past a warm name without replacing the ordinary answer", async () => {
    const { client, requests, set, visit, config } = createResources();
    await config.cache.ensureStreaming();
    const live = client.watch(task.id);
    const off = live.onChange(() => {});
    onTestFinished(() => {
      off();
    });
    expect(await client.retrieve(task.id)).toEqual(holder);
    const newer = { ...holder, name: "New" };
    set([newer]);
    const h = visit();
    await expect.poll(() => h.current).toMatchObject({ rows: [{ resource: newer }] });
    expect((await h.refresh(task))?.rows[0].resource).toEqual(newer);
    expect(await client.retrieve(task.id)).toEqual(holder);
    expect(requests).toEqual(Array(3).fill({ ids: [task.id] }));
  });

  it("reads once after the changes in one frame", async () => {
    const { push, visit, requests, set, read } = createResources();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const changed = { ...holder, name: "New" };
    set([changed]);
    push(
      new framer.Frame({
        task_action: new Series([{ key: 8 }]),
        channel_action: new Series([{ key: 1 }]),
        channel_delete: new Series([1]),
      }),
    );
    await expect.poll(() => h.current).toMatchObject({ rows: [{ resource: changed }] });
    expect(read).toHaveBeenCalledTimes(2);
    expect(requests).toHaveLength(2);
  });

  it("follows unheld changes, the return of a name and selected channel actions", async () => {
    const { push, visit, requests, set, read } = createResources();
    const h = visit();
    await expect.poll(() => h.current).toBeDefined();
    const changed = { ...holder, name: "New" };
    set([changed]);
    push(new framer.Frame({ task_action: new Series([{ key: 8 }]) }));
    await expect.poll(() => h.current).toMatchObject({ rows: [{ resource: changed }] });
    set([]);
    push(new framer.Frame({ task_delete: new Series([8]) }));
    await expect.poll(() => h.current).toMatchObject({ variant: "unresolved" });
    set([holder]);
    push(new framer.Frame({ task_action: new Series([{ key: 8 }]) }));
    await expect.poll(() => h.current).toMatchObject({ rows: [{ resource: holder }] });
    push(new framer.Frame({ channel_action: new Series([{ key: 1 }]) }));
    await expect.poll(() => requests.length).toBe(5);
    read.mockResolvedValue(undefined);
    push(new framer.Frame({ channel_delete: new Series([1]) }));
    await expect.poll(() => h.current).toMatchObject({ variant: "unavailable" });
    expect(requests).toHaveLength(5);
  });
});

describe("Pluto tools", () => {
  it("proves a reader's output with two fresh typed lookups on activation", async () => {
    const { config, read, names, notify } = createVisit();
    const key = "2172c427-fbd2-4d8a-b3a5-a5b290260845";
    const target: channel.Use = {
      id: { type: "calculation", key },
      direction: "read",
      points: [],
    };
    read.mockResolvedValue({ key: 1, uses: [target] });
    names.mockResolvedValue([
      resource.resourceZ.parse({ id: target.id, name: "Result" }),
    ]);
    const requests: unknown[] = [];
    const unary: UnaryClient = {
      use() {},
      send: async (route, req, schema, res) => {
        requests.push([route, schema.parse(req)]);
        if (route === "/calculation/retrieve")
          return res.parse({
            seq: 1,
            calculations: [{ key, output: 3, expression: "return 1" }],
          });
        return res.parse({
          seq: 1,
          channels: [
            {
              key: 3,
              calculation: key,
              calculated: true,
              name: "Result",
              dataType: "float64",
            },
          ],
        });
      },
    };
    const tools = inspector.createTools({ ...config, ...inspector.lookups(unary) });
    const h = tools.inspectChannel(1, notify);
    await expect.poll(() => h.current).toMatchObject({ variant: "used" });
    expect(requests).toHaveLength(0);
    const activated = await h.refresh(target);
    expect(activated?.output).toBe(3);
    expect(h.current).toBe(activated);
    expect(requests).toEqual([
      ["/calculation/retrieve", { where: { key: { eq: key } } }],
      ["/channel/retrieve", { where: { key: { eq: 3 } } }],
    ]);
    expect(names).toHaveBeenCalledTimes(2);
    expect(read).toHaveBeenCalledTimes(2);
  });
});

describe("The channel client binding", () => {
  it("reads one key directly and follows its first and last links", async () => {
    const { config, notify, push } = createVisit();
    const { cache } = config;
    const requests: unknown[] = [];
    let used = false;
    const unary: UnaryClient = {
      use() {},
      send: async (route, req, schema, res) => {
        expect(route).toBe("/channel/retrieve");
        requests.push(schema.parse(req));
        const request = channel.retrieveRequestZ.parse(req);
        const channels =
          request.where?.used?.eq === used
            ? [
                {
                  key: 1,
                  name: "Input",
                  dataType: "float64",
                  uses: used ? [task] : undefined,
                },
              ]
            : [];
        return res.parse({ seq: 1, channels });
      },
    };
    const endpoint = new url.URL({
      host: "fixture.invalid",
      port: 1,
      protocol: "http",
    });
    const codec = binary.JSON_CODEC;
    const file = new HTTPClient({ endpoint, codec });
    const batches = new batch.Client(unary);
    const channels = new channel.Client({
      cache,
      unary,
      batch: batches,
      writer: new channel.Writer(unary),
      node: () => 1,
      groups: new group.Client({
        cache,
        unary,
        batch: batches,
        setGroup: record.map(group.MEMBER_RULES, () => () => {
          throw new Error("Unexpected move");
        }),
      }),
      projects: new project.Client({ unary, file, cache }),
      framer: new framer.Client({
        unary,
        stream: new WebSocketClient({ endpoint, codec }),
        file,
        retrieveChannels: async () => [],
        retrieveTopLevel: async () => [],
        lookUpProject: async () => "",
      }),
    });
    config.bind = (key, changed) => channels[binding.selection](key, changed);
    await cache.ensureStreaming();
    expect(requests.shift()).toEqual({ where: { builtin: { eq: true } } });
    const first = { where: { key: { eq: 1 }, used: { eq: true } }, includeUses: true };
    const second = { where: { key: { eq: 1 }, used: { eq: false } } };
    const h = inspector.createTools(config).inspectChannel(1, notify);
    await expect.poll(() => h.current).toMatchObject({ variant: "unused" });
    expect(requests).toEqual([first, second]);
    const link = (key: number) =>
      push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([`channel:${key}`]),
        }),
      );
    used = true;
    link(2);
    link(1);
    await expect.poll(() => h.current).toMatchObject({ variant: "used" });
    expect(requests).toEqual([first, second, first]);
    expect(channels.store.has(1)).toBe(false);
    used = false;
    link(1);
    await expect.poll(() => h.current).toMatchObject({ variant: "unused" });
    h.close();
    const next = inspector.createTools(config).inspectChannel(1, notify);
    await expect.poll(() => next.current).toMatchObject({ variant: "unused" });
    expect(requests).toEqual([first, second, first, first, second, first, second]);
  });
});
