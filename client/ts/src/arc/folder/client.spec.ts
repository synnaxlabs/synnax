// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { arc } from "@/arc";
import { NotFoundError, PathError, type Synnax, ValidationError } from "@/index";
import { query } from "@/query";
import { createTestClient, waitForStreamLive } from "@/testutil";

const client = createTestClient();

const createArc = async (): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("d"),
    type: "automation",
    source: { mode: "text" },
  });

const createInRoot = async (): Promise<arc.folder.Folder> => {
  const root = await client.arcs.folders.retrieveRoot();
  return await client.arcs.folders.create({
    parent: root.key,
    name: uniqueName("d"),
  });
};

describe("arc.folder", () => {
  it("should retrieve the root folder", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    expect(root.name).toBe("Arcs");
    expect(root.parent).toBeUndefined();
  });

  it("should create a folder in its parent", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const d = await client.arcs.folders.create({
      parent: root.key,
      name: uniqueName("d"),
    });
    expect(d.parent).toBe(root.key);
    const children = await client.arcs.folders.retrieve({ parents: [root.key] });
    expect(children.map((c) => c.key)).toContain(d.key);
  });

  it("should cache a folder with a key before the Core answers", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const key = uuid.create();
    const name = uniqueName("d");
    const created = client.arcs.folders.create({ parent: root.key, key, name });
    expect(client.arcs.folders.watch(key).getCached()).toEqual({
      key,
      name,
      parent: root.key,
    });
    await created;
  });

  it("should drop the cached folder when the Core rejects the create", async () => {
    const key = uuid.create();
    const parent = uuid.create();
    const created = client.arcs.folders.create({
      parent,
      key,
      name: uniqueName("d"),
    });
    await expect(created).rejects.toThrow(`parent: arc_folder ${parent}`);
    expect(query.isLive(client.arcs.folders.watch(key).getCached())).toBe(false);
  });

  describe("name", () => {
    const rejection = 'Name "bad name" must start with a letter or underscore';

    it("should reject a create whose name is not an identifier", async () => {
      const root = await client.arcs.folders.retrieveRoot();
      const key = uuid.create();
      const created = client.arcs.folders.create({
        parent: root.key,
        key,
        name: "bad name",
      });
      await expect(created).rejects.toSatisfy(ValidationError.matches);
      await expect(created).rejects.toThrow(rejection);
      expect(query.isLive(client.arcs.folders.watch(key).getCached())).toBe(false);
    });

    it("should reject a batched create whose name is not an identifier", async () => {
      const root = await client.arcs.folders.retrieveRoot();
      expect(() =>
        client.arcs.folders.createRequest({ parent: root.key, name: "bad name" }),
      ).toThrow(rejection);
    });

    it("should reject a rename to a name that is not an identifier", async () => {
      const d = await createInRoot();
      const renamed = client.arcs.folders.rename(d.key, "bad name");
      await expect(renamed).rejects.toSatisfy(ValidationError.matches);
      await expect(renamed).rejects.toThrow(rejection);
      const [res] = await client.arcs.folders.retrieve([d.key]);
      expect(res.name).toBe(d.name);
    });
  });

  it("should rename a folder", async () => {
    const d = await createInRoot();
    const name = uniqueName("d");
    await client.arcs.folders.rename(d.key, name);
    const [res] = await client.arcs.folders.retrieve([d.key]);
    expect(res.name).toBe(name);
  });

  it("should apply a dispatched action to a folder", async () => {
    const d = await createInRoot();
    const name = uniqueName("d");
    await client.arcs.folders.dispatch(
      d.key,
      arc.folder.set({ path: ["name"], value: name }),
    );
    const [res] = await createTestClient().arcs.folders.retrieve([d.key]);
    expect(res.name).toBe(name);
  });

  it("should move a folder and its Arcs into a project and back", async () => {
    const { key: project } = await client.projects.create({ name: uniqueName("p") });
    const d = await createInRoot();
    const a = await createArc();
    await client.arcs.folders.move(arc.folder.resourceID(d.key), arc.resourceID(a.key));
    await client.arcs.folders.dispatch(
      d.key,
      arc.folder.set({ path: ["project"], value: project }),
    );
    expect((await createTestClient().arcs.retrieve(a.key)).project).toBe(project);
    await client.arcs.folders.dispatch(
      d.key,
      arc.folder.remove({ path: [], key: "project" }),
    );
    const [res] = await createTestClient().arcs.folders.retrieve([d.key]);
    expect(res.project).toBeUndefined();
    expect((await createTestClient().arcs.retrieve(a.key)).project).toBeUndefined();
  });

  it("should retrieve a folder by name", async () => {
    const d = await createInRoot();
    const res = await client.arcs.folders.retrieve(d.name);
    expect(res.key).toBe(d.key);
  });

  it("should delete a folder", async () => {
    const d = await createInRoot();
    await client.arcs.folders.delete(d.key);
    await expect(client.arcs.folders.retrieve([d.key])).rejects.toSatisfy(
      NotFoundError.matches,
    );
  });

  it("should put a new Arc in the root folder", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const a = await createArc();
    const arcs = await client.arcs.retrieve({ folders: [root.key] });
    expect(arcs.map((r) => r.key)).toContain(a.key);
  });

  it("should move an Arc into a folder", async () => {
    const d = await createInRoot();
    const a = await createArc();
    await client.arcs.folders.move(arc.folder.resourceID(d.key), arc.resourceID(a.key));
    const res = await client.arcs.retrieve({ key: a.key });
    expect(res.folder).toBe(d.key);
  });

  it("should follow an uncached Arc into and out of a watched folder", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const dest = await client.arcs.folders.create({
      parent: root.key,
      name: uniqueName("d"),
    });
    const a = await createArc();
    const move = (to: arc.folder.Key) =>
      client.arcs.folders.move(arc.folder.resourceID(to), arc.resourceID(a.key));
    const reader = createTestClient();
    await reader.connect();
    await waitForStreamLive(reader.connection);
    const list = reader.arcs.watch({ folders: [dest.key] });
    const stop = list.onChange(() => {});
    try {
      expect((await list.retrieve()).records).toEqual([]);
      const keys = () => list.getCached()?.records.map(({ key }) => key);
      await move(dest.key);
      await expect.poll(keys).toEqual([a.key]);
      await move(root.key);
      await expect.poll(keys).toEqual([]);
    } finally {
      stop();
    }
  });

  it("should move an Arc and a folder in one call", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const [dest, moved] = await Promise.all(
      [uniqueName("d"), uniqueName("d")].map(
        async (name) => await client.arcs.folders.create({ parent: root.key, name }),
      ),
    );
    const a = await createArc();
    await client.arcs.folders.move(
      arc.folder.resourceID(dest.key),
      arc.resourceID(a.key),
      arc.folder.resourceID(moved.key),
    );
    expect((await client.arcs.retrieve({ key: a.key })).folder).toBe(dest.key);
    const [res] = await createTestClient().arcs.folders.retrieve([moved.key]);
    expect(res.parent).toBe(dest.key);
  });

  describe("batch", () => {
    it("should create a folder and move an Arc into it", async () => {
      const root = await client.arcs.folders.retrieveRoot();
      const a = await createArc();
      const key = uuid.create();
      const { folders } = client.arcs;
      await client.batch.send([
        folders.createRequest({ parent: root.key, key, name: uniqueName("d") }),
        ...folders.moveRequests(arc.folder.resourceID(key), arc.resourceID(a.key)),
      ]);
      expect((await client.arcs.retrieve({ key: a.key })).folder).toBe(key);
    });

    it("should create nothing when the move fails", async () => {
      const root = await client.arcs.folders.retrieveRoot();
      const other = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("d"),
      });
      const a = await createArc();
      const clash = await client.arcs.folders.create({
        parent: other.key,
        name: a.name,
      });
      const key = uuid.create();
      const { folders } = client.arcs;
      await expect(
        client.batch.send([
          folders.createRequest({ parent: root.key, key, name: uniqueName("d") }),
          ...folders.moveRequests(
            arc.folder.resourceID(key),
            arc.resourceID(a.key),
            arc.folder.resourceID(clash.key),
          ),
        ]),
      ).rejects.toSatisfy(ValidationError.matches);
      const created = await client.arcs.folders.retrieve({ parents: [root.key] });
      expect(created.map((d) => d.key)).not.toContain(key);
    });
  });

  it("should move nothing when one entry cannot move", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const dest = await client.arcs.folders.create({
      parent: root.key,
      name: uniqueName("d"),
    });
    const name = uniqueName("d");
    await client.arcs.folders.create({ parent: dest.key, name });
    const clash = await client.arcs.folders.create({ parent: root.key, name });
    const a = await createArc();
    await expect(
      client.arcs.folders.move(
        arc.folder.resourceID(dest.key),
        arc.resourceID(a.key),
        arc.folder.resourceID(clash.key),
      ),
    ).rejects.toMatchObject({
      type: PathError.TYPE,
      path: ["requests", "1", "name"],
    });
    const res = await createTestClient().arcs.retrieve({ key: a.key });
    expect(res.folder).toBe(root.key);
  });

  const createChain = async (): Promise<arc.folder.Folder[]> => {
    const root = await client.arcs.folders.retrieveRoot();
    const mid = await client.arcs.folders.create({
      parent: root.key,
      name: uniqueName("d"),
    });
    const leaf = await client.arcs.folders.create({
      parent: mid.key,
      name: uniqueName("d"),
    });
    return [root, mid, leaf];
  };

  describe("retrieveAncestors", () => {
    it("should retrieve the folders above a folder up to the root", async () => {
      const [root, mid, leaf] = await createChain();
      expect(await client.arcs.folders.retrieveAncestors(leaf.key)).toEqual([
        mid,
        root,
      ]);
    });

    it("should return each folder above the folders once", async () => {
      const [root, mid, leaf] = await createChain();
      expect(await client.arcs.folders.retrieveAncestors([leaf.key, mid.key])).toEqual([
        root,
      ]);
    });

    it("should throw when a folder does not exist", async () => {
      await expect(
        client.arcs.folders.retrieveAncestors(uuid.create()),
      ).rejects.toSatisfy(NotFoundError.matches);
    });
  });

  describe("getCachedAncestors", () => {
    it("should give the folders that a retrieve gives", async () => {
      const [, mid, leaf] = await createChain();
      const retrieved = await client.arcs.folders.retrieveAncestors([
        leaf.key,
        mid.key,
      ]);
      expect(client.arcs.folders.getCachedAncestors([leaf.key, mid.key])).toEqual(
        retrieved,
      );
    });

    it("should return undefined when a folder above is not cached", async () => {
      const [, , leaf] = await createChain();
      const other = createTestClient();
      await other.arcs.folders.retrieve([leaf.key]);
      expect(other.arcs.folders.getCachedAncestors(leaf.key)).toBeUndefined();
    });
  });

  describe("onAncestorsChange", () => {
    it("should call the handler when a folder above changes", async () => {
      const [root, mid, leaf] = await createChain();
      await client.arcs.folders.retrieveAncestors(leaf.key);
      const handler = vi.fn();
      const stop = client.arcs.folders.onAncestorsChange(leaf.key, handler);
      const name = uniqueName("d");
      await client.arcs.folders.rename(mid.key, name);
      await expect
        .poll(() => handler.mock.lastCall?.[0])
        .toEqual([
          expect.objectContaining({ key: mid.key, name }),
          expect.objectContaining({ key: root.key }),
        ]);
      const dest = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("d"),
      });
      await client.arcs.folders.move(
        arc.folder.resourceID(dest.key),
        arc.folder.resourceID(mid.key),
      );
      await expect
        .poll(() => handler.mock.lastCall?.[0])
        .toEqual([
          expect.objectContaining({ key: mid.key }),
          expect.objectContaining({ key: dest.key }),
          expect.objectContaining({ key: root.key }),
        ]);
      stop();
    });
  });

  describe("cache of another client", () => {
    const watchFolder = async (): Promise<{
      watcher: Synnax;
      root: arc.folder.Folder;
      folder: arc.folder.Folder;
    }> => {
      const root = await client.arcs.folders.retrieveRoot();
      const folder = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("d"),
      });
      const watcher = createTestClient();
      await watcher.connect();
      await waitForStreamLive(watcher.connection);
      await watcher.arcs.folders.retrieve([folder.key]);
      return { watcher, root, folder };
    };
    const cachedOf = (
      watcher: Synnax,
      key: arc.folder.Key,
    ): arc.folder.Folder | undefined => {
      const cached = watcher.arcs.folders.watch(key).getCached();
      return query.isLive(cached) ? cached : undefined;
    };

    it("should take a rename", async () => {
      const { watcher, folder } = await watchFolder();
      const name = uniqueName("d");
      await client.arcs.folders.rename(folder.key, name);
      await expect.poll(() => cachedOf(watcher, folder.key)?.name).toBe(name);
    });

    it("should take a move", async () => {
      const { watcher, root, folder } = await watchFolder();
      const dest = await client.arcs.folders.create({
        parent: root.key,
        name: uniqueName("d"),
      });
      await client.arcs.folders.move(
        arc.folder.resourceID(dest.key),
        arc.folder.resourceID(folder.key),
      );
      await expect.poll(() => cachedOf(watcher, folder.key)?.parent).toBe(dest.key);
    });

    it("should take a delete", async () => {
      const { watcher, folder } = await watchFolder();
      await client.arcs.folders.delete(folder.key);
      await expect
        .poll(() =>
          query.Deleted.matches(watcher.arcs.folders.watch(folder.key).getCached()),
        )
        .toBe(true);
    });
  });
});
