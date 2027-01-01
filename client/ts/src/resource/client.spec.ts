// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, Series, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { label } from "@/label";
import { lineplot } from "@/lineplot";
import { query } from "@/query";
import { resource } from "@/resource";
import { status } from "@/status";
import {
  createStreamedCache,
  createTestClient,
  expectLive,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const randomToken = (): string => `res${id.create()}`;

const createGroup = async (name: string): Promise<resource.ID> =>
  group.resourceID((await client.groups.create({ scope: "channel", name })).key);

const createLabel = async (name: string): Promise<resource.ID> =>
  label.resourceID(
    (await client.labels.create({ name, color: { type: "fixed", value: "#E87E04" } }))
      .key,
  );

describe("Resource", () => {
  describe("search", () => {
    it("should return the matches of every type, closest match first", async () => {
      const token = randomToken();
      const exact = await createGroup(token);
      const partial = await createLabel(`${token} pump`);
      const found = await client.resources.search({ searchTerm: token });
      expect(found).toEqual([
        {
          key: `group:${exact.key}`,
          id: exact,
          name: token,
          rank: expect.any(Number),
          partial: false,
        },
        {
          key: `label:${partial.key}`,
          id: partial,
          name: `${token} pump`,
          rank: expect.any(Number),
          partial: false,
        },
      ]);
      expect(found[0].rank).toBeLessThan(found[1].rank);
    });

    it("should mark a match that lacks a word of the term partial", async () => {
      const token = randomToken();
      await createGroup(token);
      const found = await client.resources.search({
        searchTerm: `${token} ${randomToken()}`,
        types: ["group"],
      });
      expect(found.find((r) => r.name === token)?.partial).toBe(true);
    });

    it("should show a rename in the next search", async () => {
      const token = randomToken();
      const g = await createGroup(token);
      const params: resource.SearchParams = { searchTerm: token, types: ["group"] };
      const [before] = await client.resources.search(params);
      await client.groups.rename(g.key, `${token} renamed`);
      const [after] = await client.resources.search(params);
      expect(after.name).toEqual(`${token} renamed`);
      expect(after.rank).toBeGreaterThan(before.rank);
    });

    it("should search only the given types", async () => {
      const token = randomToken();
      await createGroup(token);
      const l = await createLabel(token);
      const found = await client.resources.search({
        searchTerm: token,
        types: ["label"],
      });
      expect(found.map((r) => r.id)).toEqual([l]);
    });

    it("should list the resources of the given types for an empty term", async () => {
      await createLabel(randomToken());
      await createLabel(randomToken());
      const page = await client.resources.search({
        searchTerm: "",
        types: ["label"],
        limit: 2,
      });
      expect(page).toHaveLength(2);
      expect(page.every((r) => r.id.type === "label")).toBe(true);
    });

    it("should refuse a negative limit", async () => {
      await expect(
        client.resources.search({ searchTerm: "pump", limit: -1 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should refuse a type that the Core cannot search", async () => {
      await expect(
        client.resources.search({ searchTerm: "pump", types: ["builtin"] }),
      ).rejects.toSatisfy(
        (e) =>
          ValidationError.matches(e) &&
          (e as Error).message === 'types: unknown resource type "builtin"',
      );
    });
  });

  describe("watch a search", () => {
    // Subscribes before the first read, so the window is maintained from its first
    // fetch and only change channels can move it afterward.
    const subscribe = async (
      params: resource.SearchParams,
    ): Promise<() => resource.Resource[] | undefined> => {
      const list = await subscribeSearch(client, params);
      return () => list.getCached()?.records;
    };

    it("should add a created resource to a subscribed list", async () => {
      const token = randomToken();
      const read = await subscribe({ searchTerm: token, types: ["group"] });
      const g = await createGroup(token);
      await expect.poll(() => read()?.map((r) => r.id)).toContainEqual(g);
    });

    it("should leave a retrieved built-in channel out of a subscribed list", async () => {
      // The term names the channel, so it would rank first if the list took it.
      const read = await subscribe({
        searchTerm: channel.SET_CHANNEL_NAME,
        types: ["channel"],
        limit: 50,
      });
      const builtin = await client.channels.retrieve(channel.SET_CHANNEL_NAME);
      const id = channel.resourceID(builtin.key);
      await client.resources.retrieve(id);
      expect(read()?.map((r) => r.id)).not.toContainEqual(id);
    });

    it("should rename a resource in a subscribed search", async () => {
      const token = randomToken();
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({ project: proj.key, name: token });
      const read = await subscribe({ searchTerm: token, types: ["lineplot"] });
      await client.linePlots.rename(plot.key, `${token} renamed`);
      const key = resource.idToString(lineplot.resourceID(plot.key));
      await expect
        .poll(() => read()?.find((r) => r.key === key)?.name)
        .toEqual(`${token} renamed`);
    });

    it("should add a held resource to a subscribed search that its rename makes it match", async () => {
      const token = randomToken();
      const other = randomToken();
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({ project: proj.key, name: token });
      const id = lineplot.resourceID(plot.key);
      await client.resources.retrieve(id);
      const read = await subscribe({ searchTerm: other, types: ["lineplot"] });
      expect(read()).toEqual([]);
      await client.linePlots.rename(plot.key, `${other} plot`);
      await expect.poll(() => read()?.map((r) => r.id)).toContainEqual(id);
    });

    // A window stays maintained for five seconds after its last unsubscribe. A poll
    // that ends half a second before then reads the maintained window, not a fetch
    // after teardown, and still gives a slow Core most of the window.
    const GRACE_MS = 5_000;
    const GRACE_MARGIN_MS = 500;

    const subscribeThenLeave = async (
      params: resource.SearchParams,
    ): Promise<{
      list: query.list.List<resource.Resource, string>;
      inGrace: () => { timeout: number };
    }> => {
      const list = client.resources.watch(params);
      const off = list.onChange(() => {});
      await list.retrieve();
      await waitForStreamLive(client.connection);
      off();
      const left = performance.now();
      const inGrace = () => ({
        timeout: GRACE_MS - GRACE_MARGIN_MS - (performance.now() - left),
      });
      return { list, inGrace };
    };

    it("should show a rename made after the last unsubscribe", async () => {
      const token = randomToken();
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({ project: proj.key, name: token });
      const params: resource.SearchParams = { searchTerm: token, types: ["lineplot"] };
      const { list, inGrace } = await subscribeThenLeave(params);
      await client.linePlots.rename(plot.key, `${token} renamed`);
      await expect
        .poll(async () => (await list.retrieve()).records[0]?.name, inGrace())
        .toEqual(`${token} renamed`);
    });

    it("should show a resource created after the last unsubscribe", async () => {
      const token = randomToken();
      const params: resource.SearchParams = { searchTerm: token, types: ["label"] };
      const { list, inGrace } = await subscribeThenLeave(params);
      const l = await createLabel(token);
      await expect
        .poll(async () => (await list.retrieve()).records.map((r) => r.id), inGrace())
        .toEqual([l]);
    });

    it("should drop a deleted resource from a subscribed search", async () => {
      const token = randomToken();
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({ project: proj.key, name: token });
      const read = await subscribe({ searchTerm: token, types: ["lineplot"] });
      await client.linePlots.delete(plot.key);
      await expect.poll(() => read()).toEqual([]);
    });
  });

  describe("watch a search that sets no limit", () => {
    // A fake Core that holds more matches than its default limit of 100.
    const createFakeCore = () => {
      const matches = Array.from({ length: 150 }, (_, i) => {
        const target: resource.ID = { type: "label", key: uuid.create() };
        return { id: target, name: `pump ${i}` };
      });
      const send = vi.fn(
        async (
          _target: string,
          req: resource.SearchParams,
          _reqZ: unknown,
          resZ: { parse: (value: unknown) => unknown },
        ) => {
          const limit = req.limit == null || req.limit === 0 ? 100 : req.limit;
          return resZ.parse({ resources: matches.slice(0, limit) });
        },
      );
      const { cache } = createStreamedCache();
      const resources = new resource.Client({
        unary: { send, use: vi.fn() } as never,
        cache,
        channels: {} as Record<resource.Type, resource.Channels | null>,
      });
      return { resources, send };
    };

    it("should fetch more matches past the Core's default limit", async () => {
      const { resources } = createFakeCore();
      const list = resources.watch({ searchTerm: "pump" });
      expect((await list.retrieve()).records).toHaveLength(100);
      const { records } = await list.more(50);
      expect(new Set(records.map((r) => r.key)).size).toEqual(150);
    });

    it("should read a limit of zero as the Core's default limit", async () => {
      const { resources } = createFakeCore();
      const list = resources.watch({ searchTerm: "pump", limit: 0 });
      expect((await list.retrieve()).records).toHaveLength(100);
    });
  });

  describe("getCached", () => {
    it("should return the window of a search read before", async () => {
      const token = randomToken();
      const l = await createLabel(token);
      const list = client.resources.watch({ searchTerm: token, types: ["label"] });
      expect((await list.retrieve()).records.map((r) => r.id)).toEqual([l]);
      expect(list.getCached()?.records.map((r) => r.id)).toEqual([l]);
    });

    it("should return undefined for a search never read", () => {
      expect(
        client.resources.watch({ searchTerm: randomToken() }).getCached(),
      ).toBeUndefined();
    });
  });

  describe("watch an ID", () => {
    it("should call the handler with the new name of a renamed resource", async () => {
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({
        project: proj.key,
        name: randomToken(),
      });
      const id = lineplot.resourceID(plot.key);
      let latest: resource.Resource | undefined;
      const off = client.resources.watch(id).onChange((answer) => {
        if (query.isLive(answer)) latest = answer;
      });
      onTestFinished(off);
      await client.resources.retrieve(id);
      await waitForStreamLive(client.connection);
      await client.linePlots.rename(plot.key, "renamed");
      await expect.poll(() => latest?.name).toEqual("renamed");
    });

    it("should read only the key of a change", () => {
      const { cache } = createStreamedCache();
      const createTable = vi.spyOn(cache, "createTable");
      new resource.Client({
        unary: { send: vi.fn(), use: vi.fn() },
        cache,
        channels: { table: { set: "table_set", delete: "table_delete" } } as Record<
          resource.Type,
          resource.Channels | null
        >,
      });
      const [{ listen }] = mustAt(createTable.mock.calls, 0);
      const listener = listen
        ?.map((spec) => spec.bind(mustAt(createTable.mock.results, 0).value))
        .find(({ channel }) => channel === "table_set");
      const readActions = vi.fn(() => []);
      const sample = {
        key: "k",
        get actions() {
          return readActions();
        },
      };
      expect(listener?.skim?.(sample)).toEqual({ key: "k" });
      expect(readActions).not.toHaveBeenCalled();
    });

    it("should show a rename that arrives during the first read", async () => {
      const target: resource.ID = { type: "range", key: uuid.create() };
      const named = (name: string) => ({
        resources: [{ key: resource.idToString(target), id: target, name }],
      });
      const { promise: read, resolve: land } = Promise.withResolvers<unknown>();
      const send = vi.fn().mockReturnValueOnce(read).mockResolvedValue(named("new"));
      const { cache, push } = createStreamedCache();
      const resources = new resource.Client({
        unary: { send, use: vi.fn() },
        cache,
        channels: { range: { set: "range_set", delete: "range_delete" } } as Record<
          resource.Type,
          resource.Channels | null
        >,
      });
      await cache.ensureStreaming();
      const live = resources.watch(target);
      onTestFinished(live.onChange(() => {}));
      const retrieved = live.retrieve();
      await expect.poll(() => send.mock.calls.length).toBe(1);
      await push(new framer.Frame({ range_set: new Series([{ key: target.key }]) }));
      land(named("old"));
      await retrieved;
      await expect.poll(() => expectLive(live.getCached()).name).toBe("new");
    });
  });

  describe("a list of IDs", () => {
    it("should call the handler with the new name of a renamed resource", async () => {
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({
        project: proj.key,
        name: randomToken(),
      });
      const ids = [lineplot.resourceID(plot.key), group.resourceID(uuid.create())];
      let latest: resource.Resource[] | undefined;
      const off = client.resources.watch(ids).onChange((answer) => {
        if (query.isLive(answer)) latest = answer;
      });
      onTestFinished(off);
      await client.resources.retrieve(ids);
      await waitForStreamLive(client.connection);
      await client.linePlots.rename(plot.key, "renamed");
      await expect.poll(() => latest?.map((r) => r.name)).toEqual(["renamed"]);
    });

    it("should drop a deleted resource from the answer", async () => {
      const proj = await client.projects.create({ name: randomToken() });
      const plot = await client.linePlots.create({
        project: proj.key,
        name: randomToken(),
      });
      const ids = [lineplot.resourceID(plot.key)];
      let latest: resource.Resource[] | undefined;
      const off = client.resources.watch(ids).onChange((answer) => {
        if (query.isLive(answer)) latest = answer;
      });
      onTestFinished(off);
      await client.resources.retrieve(ids);
      await waitForStreamLive(client.connection);
      await client.linePlots.delete(plot.key);
      await expect.poll(() => latest).toEqual([]);
    });

    it("should add a resource created again with the key of a deleted one", async () => {
      const key = uuid.create();
      const name = randomToken();
      const set = async () =>
        await client.statuses.set({ key, name, variant: "info", message: "a" });
      await set();
      const ids = [status.resourceID(key)];
      let latest: resource.Resource[] | undefined;
      const off = client.resources.watch(ids).onChange((answer) => {
        if (query.isLive(answer)) latest = answer;
      });
      onTestFinished(off);
      await client.resources.retrieve(ids);
      await waitForStreamLive(client.connection);
      await client.statuses.delete(key);
      await expect.poll(() => latest).toEqual([]);
      await set();
      await expect.poll(() => latest?.map((r) => r.name)).toEqual([name]);
    });

    it("should keep the order of the IDs when a resource is created again", async () => {
      const first = uuid.create();
      const second = uuid.create();
      const set = async (key: string) =>
        await client.statuses.set({ key, name: key, variant: "info", message: "a" });
      await set(first);
      await set(second);
      const ids = [status.resourceID(first), status.resourceID(second)];
      let latest: resource.Resource[] | undefined;
      const off = client.resources.watch(ids).onChange((answer) => {
        if (query.isLive(answer)) latest = answer;
      });
      onTestFinished(off);
      await client.resources.retrieve(ids);
      await waitForStreamLive(client.connection);
      await client.statuses.delete(first);
      await expect.poll(() => latest?.map((r) => r.name)).toEqual([second]);
      await set(first);
      await expect.poll(() => latest?.map((r) => r.name)).toEqual([first, second]);
    });

    it("should name a resource once when the IDs repeat it", async () => {
      const l = await createLabel(randomToken());
      const ids = [l, l];
      expect((await client.resources.retrieve(ids)).map((r) => r.id)).toEqual([l]);
      const cached = client.resources.watch(ids).getCached();
      expect(query.isLive(cached) && cached.map((r) => r.id)).toEqual([l]);
    });

    it("should return the cached answer of a list read before", async () => {
      const l = await createLabel(randomToken());
      await client.resources.retrieve([l]);
      const cached = client.resources.watch([l]).getCached();
      expect(query.isLive(cached) && cached.map((r) => r.id)).toEqual([l]);
    });
  });

  describe("retrieve", () => {
    it("should retrieve the name of a single resource", async () => {
      const name = randomToken();
      const id = await createLabel(name);
      expect(await client.resources.retrieve(id)).toEqual({
        key: `label:${id.key}`,
        id,
        name,
      });
    });

    it("should retrieve a resource created again with the key of a deleted one", async () => {
      const key = uuid.create();
      const name = randomToken();
      const set = async () =>
        await client.statuses.set({ key, name, variant: "info", message: "a" });
      await set();
      const id = status.resourceID(key);
      await client.resources.retrieve(id);
      let deleted = false;
      const off = client.resources.watch(id).onChange((answer) => {
        deleted = !query.isLive(answer);
      });
      onTestFinished(off);
      await waitForStreamLive(client.connection);
      await client.statuses.delete(key);
      await expect.poll(() => deleted).toBe(true);
      await set();
      await expect
        .poll(async () => (await client.resources.retrieve(id)).name)
        .toEqual(name);
    });

    it("should retrieve resources of mixed types in the order of the IDs", async () => {
      const groupName = randomToken();
      const labelName = randomToken();
      const g = await createGroup(groupName);
      const l = await createLabel(labelName);
      expect(
        (await client.resources.retrieve([l, g])).map(({ id, name }) => ({ id, name })),
      ).toEqual([
        { id: l, name: labelName },
        { id: g, name: groupName },
      ]);
    });

    it("should leave out an ID that names no resource", async () => {
      const name = randomToken();
      const l = await createLabel(name);
      const missing = label.resourceID("00000000-0000-0000-0000-000000000000");
      expect(
        (await client.resources.retrieve([missing, l])).map((r) => r.name),
      ).toEqual([name]);
    });

    it("should throw a NotFoundError when a single ID names no resource", async () => {
      const read = client.resources.retrieve(
        label.resourceID("00000000-0000-0000-0000-000000000000"),
      );
      await expect(read).rejects.toThrow(NotFoundError);
      await expect(read).rejects.toThrow(
        'Found no resource where id = "label:00000000-0000-0000-0000-000000000000"',
      );
    });
  });
});
