// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { panel } from "@/panel";
import type { project } from "@/project";
import {
  createEmptyRole,
  createPanelProject,
  createTestClient,
  expectLive,
  holdRequests,
  waitForStreamLive,
} from "@/testutil";
import type { user } from "@/user";

const client = createTestClient();

describe("Panel Client", () => {
  // Every panel here shares this project.
  let proj: project.Key;

  beforeAll(async () => {
    proj = await createPanelProject(client);
  });

  const createPanel = async (): Promise<panel.Panel> =>
    await client.panels.create({ name: `panel-${id.create()}`, project: proj });

  describe("retrieve", () => {
    it("should combine a project filter with a where", async () => {
      const scope = await createPanelProject(client);
      const kept = mustAt(
        await client.panels.create([
          { name: `panel-${id.create()}`, project: scope },
          { name: `panel-${id.create()}`, project: scope },
        ]),
        0,
      );
      const outsider = await createPanel();
      const retrieved = await client.panels.retrieve({
        where: { projects: [scope], key: { in: [kept.key, outsider.key] } },
      });
      expect(retrieved.map((p) => p.key)).toEqual([kept.key]);
    });

    it("should combine a project filter with a flat filter", async () => {
      const scope = await createPanelProject(client);
      const kept = mustAt(
        await client.panels.create([
          { name: `panel-${id.create()}`, project: scope },
          { name: `panel-${id.create()}`, project: scope },
        ]),
        0,
      );
      const outsider = await createPanel();
      const retrieved = await client.panels.retrieve({
        projects: [scope],
        key: [kept.key, outsider.key],
      });
      expect(retrieved.map((p) => p.key)).toEqual([kept.key]);
    });
  });

  describe("setProjectRequest", () => {
    it("should move a panel into another project", async () => {
      const p = await createPanel();
      const dest = await createPanelProject(client);
      await client.batch.send(client.panels.setProjectRequest(p.key, dest));
      expect((await client.panels.retrieve(p.key)).project).toEqual(dest);
    });
  });

  describe("drafts", () => {
    const createOwner = async (): Promise<user.Key> => {
      const role = await createEmptyRole(client);
      const u = await client.users.create({
        name: "owner",
        role: role.key,
      });
      return u.key;
    };

    it("should match the panels visible to one user", async () => {
      const scope = await createPanelProject(client);
      const [mine, theirs] = await Promise.all([createOwner(), createOwner()]);
      const where = panel.visibleTo(scope, mine);
      const list = client.panels.watch({ where });
      const off = list.onChange(vi.fn());
      expect((await list.retrieve()).records).toEqual([]);
      const created = await client.panels.create([
        { name: `panel-${id.create()}`, project: scope },
        { name: `panel-${id.create()}`, project: scope, owner: mine },
        { name: `panel-${id.create()}`, project: scope, owner: theirs },
      ]);
      const expected = [mustAt(created, 0).key, mustAt(created, 1).key].sort();
      const cached = expectLive(list.getCached()).records.map((p) => p.key);
      expect(cached.sort()).toEqual(expected);
      const retrieved = await client.panels.retrieve({ where });
      expect(retrieved.map((p) => p.key).sort()).toEqual(expected);
      off();
    });
  });

  describe("rename", () => {
    it("should cache the new name before the send resolves", async () => {
      const pan = await createPanel();
      const renamed = client.panels.rename(pan.key, "renamed");
      expect(expectLive(client.panels.watch(pan.key).getCached()).name).toEqual(
        "renamed",
      );
      await renamed;
    });

    it("should restore the previous name when the Core rejects it", async () => {
      const pan = await createPanel();
      await expect(client.panels.rename(pan.key, "")).rejects.toThrow("name: required");
      expect(expectLive(client.panels.watch(pan.key).getCached()).name).toEqual(
        pan.name,
      );
    });

    it("should not resend a stored batch when a different request fails", async () => {
      const other = await createPanel();
      let sent = 0;
      const writer = createTestClient({
        middleware: [
          async (ctx, next) => {
            const result = await next(ctx);
            if (ctx.target.endsWith("/panel/dispatch") && ++sent === 2)
              await client.panels.rename(other.key, "");
            return result;
          },
        ],
      });
      const { key } = await writer.panels.create({ name: id.create(), project: proj });
      const hold = holdRequests(writer, "/panel/dispatch");
      const first = writer.panels.rename(key, "first");
      await expect.poll(hold.sent).toBe(1);
      const two = writer.panels.rename(key, "second");
      const three = writer.panels.rename(key, "third");
      hold.release();
      await first;
      const results = await Promise.allSettled([two, three]);
      expect(sent).toBe(2);
      expect(results.map((r) => r.status)).toEqual(["rejected", "rejected"]);
      expect((await createTestClient().panels.retrieve(key)).name).toBe("third");
    });

    it("should settle a rename batched with a refused rename once both settle", async () => {
      // Holds each rename until the spec lets it go.
      const gates: Array<PromiseWithResolvers<void>> = [];
      const held = createTestClient({
        middleware: [
          async (ctx, next) => {
            if (ctx.target.endsWith("/panel/dispatch")) {
              const gate = Promise.withResolvers<void>();
              gates.push(gate);
              await gate.promise;
            }
            return await next(ctx);
          },
        ],
      });
      await held.connect();
      await waitForStreamLive(held.connection);
      const pan = await held.panels.create({
        name: `panel-${id.create()}`,
        project: proj,
      });
      const first = held.panels.rename(pan.key, "first");
      await expect.poll(() => gates).toHaveLength(1);
      const good = held.panels.rename(pan.key, "good");
      const refused = held.panels.rename(pan.key, "");
      mustAt(gates, 0).resolve();
      await first;
      await expect.poll(() => gates).toHaveLength(2);
      let atSettle: string | undefined;
      const settled = held.panels.settled(pan.key).then(() => {
        atSettle = expectLive(held.panels.watch(pan.key).getCached()).name;
      });
      // The Core refuses the batch, and each rename then goes out alone.
      mustAt(gates, 1).resolve();
      await expect.poll(() => gates).toHaveLength(3);
      mustAt(gates, 2).resolve();
      await good;
      await expect.poll(() => gates).toHaveLength(4);
      mustAt(gates, 3).resolve();
      await expect(refused).rejects.toThrow("name: required");
      await settled;
      expect(atSettle).toEqual("good");
      expect((await createTestClient().panels.retrieve(pan.key)).name).toEqual("good");
    });

    it("should undo a whole gesture after the Core refuses its last rename", async () => {
      const writer = createTestClient();
      await writer.connect();
      await waitForStreamLive(writer.connection);
      const { panels } = writer;
      const { key } = await panels.create({ name: id.create(), project: proj });
      const hold = holdRequests(writer, "/panel/dispatch");
      const first = panels.rename(key, "before");
      await expect.poll(hold.sent).toBe(1);
      const gesture = panels.beginTransaction(key);
      const rename = panels.beginTransaction(key, "first rename");
      rename.add(panel.set({ path: ["name"], value: "middle" }));
      const middle = rename.commit();
      const after = panels.dispatch(key, panel.set({ path: ["name"], value: "after" }));
      const refused = panels.rename(key, "");
      expect(await gesture.commit({ gathers: true })).toBe(false);
      hold.release();
      await expect(refused).rejects.toThrow("name: required");
      await Promise.all([first, middle, after]);
      await panels.settled(key);
      expect(hold.sent()).toBe(5);
      expect((await createTestClient().panels.retrieve(key)).name).toBe("after");
      expect(await panels.undo(key)).toBe(true);
      await panels.settled(key);
      expect((await createTestClient().panels.retrieve(key)).name).toBe("before");
      expect(expectLive(panels.watch(key).getCached()).name).toBe("before");
      expect(panels.hasUndo(key)).toBe(false);
    });
  });

  describe("create", () => {
    it("should send a dispatch made during the create after the create", async () => {
      const key = uuid.create();
      const tab = panel.tabZ.parse({ variant: "view", type: "test" });
      const sending = Promise.withResolvers<void>();
      // Holds the create back so the dispatch would reach the Core first.
      const delayed = createTestClient({
        middleware: [
          async (ctx, next) => {
            if (ctx.target.endsWith("/panel/create")) {
              sending.resolve();
              await sleep.sleep(TimeSpan.milliseconds(200));
            }
            return await next(ctx);
          },
        ],
      });
      await delayed.connect();
      const created = delayed.panels.create({
        key,
        name: `panel-${id.create()}`,
        project: proj,
      });
      await sending.promise;
      const dispatched = delayed.panels.dispatch(
        key,
        panel.insertTabs({ tabs: [tab] }),
      );
      await created;
      expect(await dispatched).toBe(true);
      const cached = expectLive(delayed.panels.watch(key).getCached());
      expect(panel.findTab(cached.root, tab.key)).toEqual(tab);
      const stored = await createTestClient().panels.retrieve(key);
      expect(panel.findTab(stored.root, tab.key)).toEqual(tab);
    });
  });

  describe("cache", () => {
    it("should report a panel that another client creates", async () => {
      const other = createTestClient();
      await other.connect();
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.panels.onSet((v) => seen.push(v.key));
      const created = await createPanel();
      await expect.poll(() => seen).toContain(created.key);
      stop();
    });

    it("should report a panel that another client deletes", async () => {
      const created = await createPanel();
      const other = createTestClient();
      await other.panels.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.panels.onDelete((key) => deleted.push(key));
      await client.panels.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
