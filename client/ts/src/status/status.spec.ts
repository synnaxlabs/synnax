// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { id, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { channel } from "@/channel";
import { DataType, NotFoundError, PathError, ValidationError } from "@/index";
import type { query } from "@/query";
import { status } from "@/status";
import {
  countRequests,
  createTestClient,
  expectLive,
  holdResponses,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

describe("Status", () => {
  describe("set", () => {
    it("should keep a set that lands before an older fetch", async () => {
      const s = await client.statuses.set({ variant: "info", message: "before" });
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.statuses.retrieve(s.key);
      const { responded, release } = holdResponses(local, "/status/retrieve");
      const fetching = local.statuses.retrieve({ key: { eq: s.key } });
      await responded;
      await client.statuses.set({ ...s, message: "after" });
      await expect
        .poll(() => expectLive(local.statuses.watch(s.key).getCached()).message)
        .toBe("after");
      release();
      await fetching;
      expect(expectLive(local.statuses.watch(s.key).getCached()).message).toBe("after");
    });
    it("should create a new status", async () => {
      const s = await client.statuses.set({
        name: "Test Status",
        key: "test-status-1",
        variant: "info",
        message: "This is a test status",
        time: TimeStamp.now(),
      });
      expect(s.key).toBe("test-status-1");
      expect(s.name).toBe("Test Status");
      expect(s.variant).toBe("info");
      expect(s.message).toBe("This is a test status");
    });

    it("should give a status with no key a UUID key", async () => {
      const s = await client.statuses.set({ variant: "info", message: "keyless" });
      expect(z.uuid().safeParse(s.key).success).toBe(true);
      const local = status.create({ variant: "info", message: "local" });
      expect(z.uuid().safeParse(local.key).success).toBe(true);
    });

    it("should update an existing status", async () => {
      const key = "test-status-update";
      await client.statuses.set({
        name: "Original Status",
        key,
        variant: "info",
        message: "Original message",
        time: TimeStamp.now(),
      });

      const updated = await client.statuses.set({
        name: "Updated Status",
        key,
        variant: "warning",
        message: "Updated message",
        time: TimeStamp.now(),
      });

      expect(updated.key).toBe(key);
      expect(updated.name).toBe("Updated Status");
      expect(updated.variant).toBe("warning");
      expect(updated.message).toBe("Updated message");
    });

    it("should create multiple statuses at once", async () => {
      const statuses = await client.statuses.set([
        {
          name: "Status 1",
          key: "batch-1",
          variant: "success",
          message: "First batch status",
          time: TimeStamp.now(),
        },
        {
          name: "Status 2",
          key: "batch-2",
          variant: "error",
          message: "Second batch status",
          time: TimeStamp.now(),
        },
      ]);

      expect(statuses).toHaveLength(2);
      expect(statuses[0].key).toBe("batch-1");
      expect(statuses[1].key).toBe("batch-2");
    });

    it("should keep the stored labels on an update and ignore the carried ones", async () => {
      const [held, carried] = await client.labels.create([
        { name: `Held ${id.create()}`, color: { type: "fixed", value: "#0000FF" } },
        { name: `Carried ${id.create()}`, color: { type: "fixed", value: "#FF0000" } },
      ]);
      const key = uuid.create();
      await client.statuses.set({
        key,
        variant: "info",
        message: "a",
        labels: [held.key],
      });
      let duringWrite: status.Status["labels"] | undefined;
      const updated = await client.statuses.set(
        { key, variant: "info", message: "b", labels: [carried.key] },
        {
          onOptimistic: () => {
            duringWrite = client.statuses.store.get(key)?.labels;
          },
        },
      );
      expect(duringWrite).toEqual([held.key]);
      expect(updated.labels).toEqual([held.key]);
    });
  });

  describe("owner", () => {
    const createOwner = async () =>
      channel.resourceID(
        (
          await client.channels.create({
            name: `owner_${id.create()}`,
            dataType: DataType.FLOAT32,
            virtual: true,
          })
        ).key,
      );

    it("should write an owned status to the status its owner holds", async () => {
      const owner = await createOwner();
      const first = await client.statuses.set({ owner, variant: "info", message: "a" });
      const second = await client.statuses.set({
        owner,
        key: uuid.create(),
        variant: "warning",
        message: "b",
      });
      expect(second.key).toEqual(first.key);
      expect(second.message).toEqual("b");
      expect(second.owner).toEqual(owner);
    });

    it("should keep the stored owner in the optimistic status of a set by key", async () => {
      const owner = await createOwner();
      const created = await client.statuses.set({
        owner,
        variant: "info",
        message: "a",
      });
      let duringWrite: string | undefined;
      await client.statuses.set(
        { key: created.key, variant: "warning", message: "b" },
        {
          onOptimistic: () => {
            duringWrite = client.statuses.ownedBy(owner)?.key;
          },
        },
      );
      expect(duringWrite).toEqual(created.key);
    });

    it("should retrieve the statuses that resources own", async () => {
      const owner = await createOwner();
      const created = await client.statuses.set({
        owner,
        variant: "info",
        message: "a",
      });
      const res = await client.statuses.retrieve({ owners: [owner] });
      expect(res.map(({ key }) => key)).toEqual([created.key]);
    });

    it("should find the cached status a resource owns", async () => {
      const owner = await createOwner();
      const created = await client.statuses.set({
        owner,
        variant: "info",
        message: "a",
      });
      expect(client.statuses.ownedBy(owner)?.key).toEqual(created.key);
    });

    it(
      "should retrieve the statuses of several owners in one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const owners = await Promise.all([createOwner(), createOwner()]);
        await Promise.all(
          owners.map(
            async (owner) =>
              await client.statuses.set({ owner, variant: "info", message: "a" }),
          ),
        );
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          owners.map(async (owner) => await local.statuses.retrieveOwned([owner])),
        );
        expect(res.map((statuses) => statuses.map((s) => s.owner))).toEqual(
          owners.map((owner) => [owner]),
        );
        expect(count.to("/status/retrieve")).toHaveLength(1);
      },
    );

    it("should not cache an owned status it holds no key for before the write commits", async () => {
      const owner = await createOwner();
      const created = await client.statuses.set({
        owner,
        variant: "info",
        message: "a",
      });
      const observer = createTestClient();
      let duringWrite: status.Status | undefined;
      const updated = await observer.statuses.set(
        { owner, variant: "warning", message: "b" },
        {
          onOptimistic: () => {
            duringWrite = observer.statuses.ownedBy(owner);
          },
        },
      );
      expect(duringWrite).toBeUndefined();
      expect(updated.key).toEqual(created.key);
      expect(observer.statuses.ownedBy(owner)?.key).toEqual(created.key);
    });

    it("should replace a local status with the status the Core sets", async () => {
      const owner = await createOwner();
      const local = status.create({ owner, variant: "loading", message: "local" });
      client.statuses.setLocal(local);
      const created = await client.statuses.set({
        owner,
        variant: "info",
        message: "a",
      });
      expect(created.key).toEqual(local.key);
      expect(client.statuses.ownedBy(owner)).toMatchObject({
        key: created.key,
        variant: "info",
        message: "a",
      });
    });
  });

  describe("optimistic set", () => {
    const createCrude = (overrides: Partial<status.Crude> = {}): status.Crude => ({
      key: `optimistic-${id.create()}`,
      name: "Optimistic Status",
      variant: "info",
      message: "Optimistic message",
      time: TimeStamp.now(),
      ...overrides,
    });

    it("should cache the status before the write commits", async () => {
      const crude = createCrude();
      let duringWrite: query.Cached<status.Status> | undefined;
      await client.statuses.set(crude, {
        onOptimistic: () => {
          duringWrite = client.statuses.watch(crude.key as status.Key).getCached();
        },
      });
      expect(expectLive(duringWrite).message).toEqual(crude.message);
    });

    it("should cache every status of a batch before the write commits", async () => {
      const first = createCrude();
      const second = createCrude();
      let duringWrite: Array<query.Cached<status.Status> | undefined> = [];
      await client.statuses.set([first, second], {
        onOptimistic: () => {
          duringWrite = [first, second].map(({ key }) =>
            client.statuses.watch(key as status.Key).getCached(),
          );
        },
      });
      expect(duringWrite.map((s) => expectLive(s).message)).toEqual([
        first.message,
        second.message,
      ]);
    });

    it("should stamp a key and a time onto a status that carries neither", async () => {
      const message = `unkeyed-${id.create()}`;
      const created = await client.statuses.set({ variant: "info", message });
      expect(created.key).not.toHaveLength(0);
      expect(created.time.valueOf()).toBeGreaterThan(0n);
      expect(
        expectLive(client.statuses.watch(created.key).getCached()).message,
      ).toEqual(message);
    });

    it("should keep the details of a schema-parametrized status", async () => {
      const detailsSchema = z.object({ count: z.number() });
      const crude = createCrude();
      let duringWrite: query.Cached<status.Status<typeof detailsSchema>> | undefined;
      await client.statuses.set<typeof detailsSchema>(
        { ...crude, details: { count: 5 } },
        {
          detailsSchema,
          onOptimistic: () => {
            duringWrite = client.statuses
              .watch(crude.key as status.Key)
              .getCached() as query.Cached<status.Status<typeof detailsSchema>>;
          },
        },
      );
      expect(expectLive(duringWrite).details).toEqual({ count: 5 });
    });

    it("should drop the optimistic status when the write fails", async () => {
      const crude = createCrude();
      await expect(
        client.statuses.set(crude, {
          onOptimistic: () => {
            throw new Error("write failed");
          },
        }),
      ).rejects.toThrow("write failed");
      expect(
        client.statuses.watch(crude.key as status.Key).getCached(),
      ).toBeUndefined();
    });

    it("should leave no corpse behind when the write fails", async () => {
      const crude = createCrude();
      const key = crude.key as status.Key;
      await client.statuses.set(crude);
      // Another client owns the record, and this one neither streams nor subscribes, so
      // nothing puts the record in its cache before the rollback.
      const observer = createTestClient();
      await expect(
        observer.statuses.set(
          { ...crude, message: "replacement" },
          {
            onOptimistic: () => {
              throw new Error("write failed");
            },
          },
        ),
      ).rejects.toThrow("write failed");
      expect(observer.statuses.watch(key).getCached()).toBeUndefined();
      expect((await observer.statuses.retrieve(key)).message).toEqual(crude.message);
    });

    it("should restore the previous status when the write fails", async () => {
      const crude = createCrude();
      const created = await client.statuses.set(crude);
      await expect(
        client.statuses.set(
          { ...crude, message: "replacement" },
          {
            onOptimistic: () => {
              throw new Error("write failed");
            },
          },
        ),
      ).rejects.toThrow("write failed");
      expect(
        expectLive(client.statuses.watch(created.key).getCached()).message,
      ).toEqual(created.message);
    });
  });

  describe("retrieve", () => {
    it(
      "coalesces concurrent single retrieves into one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const keys = [id.create(), id.create()];
        await Promise.all(
          keys.map(
            async (key) =>
              await client.statuses.set({
                key,
                name: "Coalesce Test",
                variant: "info",
                message: "coalesce",
                time: TimeStamp.now(),
              }),
          ),
        );
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          keys.map(async (key) => await local.statuses.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(keys);
        expect(count.to("/status/retrieve")).toHaveLength(1);
      },
    );

    it("does not reject concurrent retrieves when a key in the window is missing", async () => {
      const s = await client.statuses.set({
        key: id.create(),
        name: "Isolation Test",
        variant: "info",
        message: "isolation",
        time: TimeStamp.now(),
      });
      const local = createTestClient();
      await local.connect();
      const [ok, missing] = await Promise.allSettled([
        local.statuses.retrieve(s.key),
        local.statuses.retrieve(`missing-${id.create()}`),
      ]);
      expect(ok.status).toEqual("fulfilled");
      expect(missing.status).toEqual("rejected");
      if (missing.status === "rejected")
        expect(NotFoundError.matches(missing.reason)).toBe(true);
    });

    it("should retrieve a status by key", async () => {
      const created = await client.statuses.set({
        name: "Retrieve Test",
        key: "retrieve-test",
        variant: "loading",
        message: "Test retrieve",
        time: TimeStamp.now(),
      });

      const retrieved = await client.statuses.retrieve("retrieve-test");
      expect(retrieved.key).toBe(created.key);
      expect(retrieved.name).toBe(created.name);
      expect(retrieved.variant).toBe(created.variant);
    });

    it("should retrieve a single status when detailsSchema is explicitly undefined", async () => {
      const created = await client.statuses.set({
        name: "Undefined Schema Test",
        key: "undefined-schema-test",
        variant: "info",
        message: "Test undefined schema",
        time: TimeStamp.now(),
      });

      const retrieved = await client.statuses.retrieve({
        key: "undefined-schema-test",
        detailsSchema: undefined,
      });
      expect(Array.isArray(retrieved)).toBe(false);
      expect(retrieved.key).toBe(created.key);
      expect(retrieved.name).toBe(created.name);
    });

    it("should retrieve multiple statuses by keys", async () => {
      await client.statuses.set([
        {
          name: "Multi 1",
          key: "multi-1",
          variant: "info",
          message: "First",
          time: TimeStamp.now(),
        },
        {
          name: "Multi 2",
          key: "multi-2",
          variant: "warning",
          message: "Second",
          time: TimeStamp.now(),
        },
      ]);

      const statuses = await client.statuses.retrieve(["multi-1", "multi-2"]);

      expect(statuses).toHaveLength(2);
      const keys = statuses.map((s) => s.key);
      expect(keys).toContain("multi-1");
      expect(keys).toContain("multi-2");
    });

    it("should search for statuses", async () => {
      const uniqueName = `SearchableStatus_${id.create()}`;
      await client.statuses.set({
        name: uniqueName,
        key: `searchable-${id.create()}`,
        variant: "info",
        message: "Searchable status",
        time: TimeStamp.now(),
      });

      const results = await client.statuses.retrieve({ searchTerm: uniqueName });
      expect(results.some((s) => s.name === uniqueName)).toBe(true);
    });

    it("should page with a limit and a cursor", async () => {
      const keys = [];
      for (let i = 0; i < 5; i++) {
        const key = `paginate-${i}-${id.create()}`;
        keys.push(key);
        await client.statuses.set({
          name: `Paginate ${i}`,
          key,
          variant: "info",
          message: `Message ${i}`,
          time: TimeStamp.now(),
        });
      }

      const page1 = await client.statuses.retrieve({ key: keys, limit: 2 });

      const page2 = await client.statuses.retrieve({
        key: keys,
        limit: 2,
        after: { key: page1[1].key },
      });

      expect(page1).toHaveLength(2);
      expect(page2).toHaveLength(2);

      const page1Keys = page1.map((s) => s.key);
      const page2Keys = page2.map((s) => s.key);
      expect(page1Keys.some((k) => page2Keys.includes(k))).toBe(false);
    });

    it("should retrieve a status with a details schema", async () => {
      const detailsSchema = z.object({
        name: z.string(),
        key: z.string(),
      });
      const s = await client.statuses.set<typeof detailsSchema>({
        name: "Details Schema",
        key: "details-schema",
        variant: "info",
        message: "Test",
        time: TimeStamp.now(),
        details: {
          name: "Details Schema",
          key: "details-schema",
        },
      });
      const retrieved = await client.statuses.retrieve<typeof detailsSchema>({
        key: s.key,
        detailsSchema,
      });
      expect(retrieved.key).toBe(s.key);
      expect(retrieved.name).toBe(s.name);
      expect(retrieved.details).toBeDefined();
      expect(retrieved.details.name).toBe(s.details.name);
      expect(retrieved.details.key).toBe(s.details.key);
    });
  });

  describe("rename", () => {
    it("should rename a status and keep its other fields", async () => {
      const key = `status-rename-${id.create()}`;
      await client.statuses.set({
        name: "status-rename",
        key,
        variant: "warning",
        message: "keep me",
        time: TimeStamp.now(),
      });
      await client.statuses.rename(key, "status-renamed");
      const retrieved = await createTestClient().statuses.retrieve({ key });
      expect(retrieved.name).toBe("status-renamed");
      expect(retrieved.variant).toBe("warning");
      expect(retrieved.message).toBe("keep me");
    });
    it("should update the cache of another client", async () => {
      const remote = createTestClient();
      const key = `status-rename-remote-${id.create()}`;
      await client.statuses.set({
        name: "status-rename-remote",
        key,
        variant: "info",
        message: "",
        time: TimeStamp.now(),
      });
      expect((await client.statuses.retrieve({ key })).name).toBe(
        "status-rename-remote",
      );
      const name = `status-renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await remote.statuses.rename(key, name);
      await expect
        .poll(async () => (await client.statuses.retrieve({ key })).name)
        .toBe(name);
    });
  });

  describe("dispatch", () => {
    it("should set the labels of a status", async () => {
      const key = `status-dispatch-labels-${id.create()}`;
      await client.statuses.set({
        name: "status-dispatch-labels",
        key,
        variant: "info",
        message: "",
        time: TimeStamp.now(),
      });
      const l = await client.labels.create({
        name: `dispatch ${id.create()}`,
        color: { type: "fixed", value: "#FF0000" },
      });
      await client.statuses.dispatch(
        key,
        status.set({ path: ["labels"], value: [l.key] }),
      );
      const retrieved = await createTestClient().statuses.retrieve({ key });
      expect(retrieved.labels).toEqual([l.key]);
    });
    it("should reject a path the Core does not patch", async () => {
      const key = `status-dispatch-message-${id.create()}`;
      await client.statuses.set({
        name: "status-dispatch-message",
        key,
        variant: "info",
        message: "keep me",
        time: TimeStamp.now(),
      });
      await expect(
        client.statuses.dispatch(
          key,
          status.set({ path: ["message"], value: "changed" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect((await createTestClient().statuses.retrieve({ key })).message).toBe(
        "keep me",
      );
    });
  });

  describe("editLabels", () => {
    const createStatus = async (): Promise<status.Key> => {
      const key = `status-edit-labels-${id.create()}`;
      await client.statuses.set({
        name: "status-edit-labels",
        key,
        variant: "info",
        message: "",
        time: TimeStamp.now(),
      });
      return key;
    };
    const createLabels = async () =>
      await client.labels.create([
        {
          name: `Label One ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
        {
          name: `Label Two ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
      ]);
    const labelsOf = async (key: status.Key) =>
      (await createTestClient().statuses.retrieve({ key })).labels.toSorted();

    it("should add labels and keep the ones the status holds", async () => {
      const [l1, l2] = await createLabels();
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key] });
      await client.statuses.editLabels(key, { added: [l2.key] });
      expect(await labelsOf(key)).toEqual([l1.key, l2.key].toSorted());
    });
    it("should keep labels in the order they were added", async () => {
      const [l1, l2] = await createLabels();
      const [l3] = await client.labels.create([
        {
          name: `Label Three ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
      ]);
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key] });
      await client.statuses.editLabels(key, { added: [l2.key, l3.key] });
      const order = [l1.key, l2.key, l3.key];
      expect(expectLive(client.statuses.watch(key).getCached()).labels).toEqual(order);
      expect((await createTestClient().statuses.retrieve({ key })).labels).toEqual(
        order,
      );
    });
    it("should remove labels and keep the others", async () => {
      const [l1, l2] = await createLabels();
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key, l2.key] });
      await client.statuses.editLabels(key, { removed: [l1.key] });
      expect(await labelsOf(key)).toEqual([l2.key]);
    });
    it("should add and remove labels in one edit", async () => {
      const [l1, l2] = await createLabels();
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key] });
      await client.statuses.editLabels(key, { added: [l2.key], removed: [l1.key] });
      expect(await labelsOf(key)).toEqual([l2.key]);
      expect(expectLive(client.statuses.watch(key).getCached()).labels).toEqual([
        l2.key,
      ]);
    });
    it("should keep showing a label edit while the Core writes the status", async () => {
      const [l1, l2] = await createLabels();
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key] });
      const other = createTestClient();
      onTestFinished(async () => await other.close());
      const shown: status.Status[] = [];
      onTestFinished(
        client.statuses.onSet((s) => {
          if (s.key === key) shown.push(s);
        }),
      );
      // A set keeps the stored labels, so the Core writes the labels before the edit.
      const writeMessage = async (): Promise<void> => {
        const { promise, resolve } = Promise.withResolvers<void>();
        const stop = client.statuses.onWrite((s) => {
          if (s.key === key && s.message === "updated") resolve();
        });
        try {
          await other.statuses.set({
            key,
            name: "status-edit-labels",
            variant: "info",
            message: "updated",
            time: TimeStamp.now(),
          });
          await promise;
        } finally {
          stop();
        }
      };
      await client.statuses.editLabels(
        key,
        { added: [l2.key] },
        { onOptimistic: writeMessage },
      );
      expect(shown.map(({ labels }) => labels)).not.toContainEqual([l1.key]);
      const cached = expectLive(client.statuses.watch(key).getCached());
      expect(cached.message).toBe("updated");
      expect(cached.labels).toEqual([l1.key, l2.key]);
    });
    it("should send the edits of a status in the order they were made", async () => {
      const labels = await client.labels.create(
        [1, 2, 3, 4, 5].map((i) => ({
          name: `Label ${i} ${id.create()}`,
          color: { type: "fixed" as const, value: "#E774D0" },
        })),
      );
      const key = await createStatus();
      await Promise.all(
        labels.map(
          async ({ key: l }) => await client.statuses.editLabels(key, { added: [l] }),
        ),
      );
      const order = labels.map(({ key: l }) => l);
      expect((await createTestClient().statuses.retrieve({ key })).labels).toEqual(
        order,
      );
    });
    it("should take a failed edit out of the cache and throw its error", async () => {
      const [l1, l2] = await createLabels();
      const key = await createStatus();
      await client.statuses.editLabels(key, { added: [l1.key] });
      await expect(
        client.statuses.editLabels(
          key,
          { added: [l2.key] },
          {
            onOptimistic: () => {
              throw new Error("the edit failed");
            },
          },
        ),
      ).rejects.toThrow("the edit failed");
      expect(expectLive(client.statuses.watch(key).getCached()).labels).toEqual([
        l1.key,
      ]);
      expect(await labelsOf(key)).toEqual([l1.key]);
    });
    it("should send nothing for an empty edit", async () => {
      await expect(
        client.statuses.editLabels(`status-missing-${id.create()}`, {}),
      ).resolves.toBeUndefined();
    });
  });

  describe("setLabelsRequest", () => {
    it("should replace the labels in the same batch as a set", async () => {
      const [l1, l2] = await client.labels.create([
        {
          name: `Label One ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
        {
          name: `Label Two ${id.create()}`,
          color: { type: "fixed", value: "#E774D0" },
        },
      ]);
      const key = uuid.create();
      await client.statuses.set({
        key,
        name: "status-set-labels",
        variant: "info",
        message: "",
        time: TimeStamp.now(),
      });
      await client.statuses.editLabels(key, { added: [l1.key] });
      await client.batch.send([
        client.statuses.setRequest({
          key,
          name: "status-set-labels",
          variant: "success",
          message: "",
          time: TimeStamp.now(),
        }),
        client.statuses.setLabelsRequest(key, [l2.key]),
      ]);
      const retrieved = await createTestClient().statuses.retrieve({ key });
      expect(retrieved.variant).toBe("success");
      expect(retrieved.labels).toEqual([l2.key]);
    });
  });

  describe("delete", () => {
    it("should delete a status by key", async () => {
      const s = await client.statuses.set({
        name: "To Delete",
        key: "delete-me",
        variant: "error",
        message: "Will be deleted",
        time: TimeStamp.now(),
      });

      await client.statuses.delete(s.key);

      await expect(async () => await client.statuses.retrieve(s.key)).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should delete multiple statuses", async () => {
      const keys = ["del-1", "del-2", "del-3"];
      await client.statuses.set(
        keys.map<status.Crude>((key) => ({
          name: `Delete ${key}`,
          key,
          variant: "info",
          message: "To be deleted",
          time: TimeStamp.now(),
        })),
      );

      await client.statuses.delete(keys);

      expect(await client.statuses.retrieve({ key: keys })).toHaveLength(0);
    });

    it("should be idempotent", async () => {
      const key = "idempotent-delete";

      await expect(client.statuses.delete(key)).resolves.not.toThrow();

      await client.statuses.set({
        name: "Idempotent",
        key,
        variant: "info",
        message: "Test",
        time: TimeStamp.now(),
      });

      await client.statuses.delete(key);

      await expect(client.statuses.delete(key)).resolves.not.toThrow();
    });
  });

  describe("with labels", () => {
    it("should correctly retrieve a status with labels attached", async () => {
      const label1 = await client.labels.create({
        name: `Label 1 ${id.create()}`,
        color: { type: "fixed", value: "#0000FF" },
      });
      const label2 = await client.labels.create({
        name: `Label 2 ${id.create()}`,
        color: { type: "fixed", value: "#FF0000" },
      });
      const stat = await client.statuses.set({
        name: "Idempotent",
        key: uuid.create(),
        variant: "info",
        message: "Test",
        time: TimeStamp.now(),
      });
      await client.statuses.editLabels(stat.key, { added: [label1.key, label2.key] });

      const local = createTestClient();
      const retrievedStat = await local.statuses.retrieve({ key: stat.key });
      expect(retrievedStat.key).toEqual(stat.key);
      expect(retrievedStat.labels.toSorted()).toEqual(
        [label1.key, label2.key].toSorted(),
      );
    });

    it("should update a subscribed labels answer when labels change", async () => {
      const lbl = await client.labels.create({
        name: `Membership Label ${id.create()}`,
        color: { type: "fixed", value: "#00FF00" },
      });
      const member = uuid.create();
      const joiner = uuid.create();
      await client.statuses.set([
        {
          name: "Member",
          key: member,
          variant: "info",
          message: "member",
          time: TimeStamp.now(),
        },
        {
          name: "Joiner",
          key: joiner,
          variant: "info",
          message: "joiner",
          time: TimeStamp.now(),
        },
      ]);
      await client.statuses.editLabels(member, { added: [lbl.key] });
      const list = client.statuses.watch({ where: { labels: [lbl.key] } });
      const off = list.onChange(() => {});
      try {
        const initial = await list.retrieve();
        expect(initial.records.map((s) => s.key)).toEqual([member]);
        await waitForStreamLive(client.connection);
        await client.statuses.editLabels(joiner, { added: [lbl.key] });
        await expect
          .poll(() => list.getCached()?.records.some((s) => s.key === joiner))
          .toBe(true);
        await client.statuses.editLabels(member, { removed: [lbl.key] });
        await expect
          .poll(() => list.getCached()?.records.every((s) => s.key !== member))
          .toBe(true);
      } finally {
        off();
      }
    });
  });

  describe("retrieve with variants filter", () => {
    it("should filter statuses by a single variant", async () => {
      const prefix = `variant-filter-${id.create()}`;
      await client.statuses.set([
        {
          name: "Success",
          key: `${prefix}-success`,
          variant: "success",
          message: "ok",
          time: TimeStamp.now(),
        },
        {
          name: "Error",
          key: `${prefix}-error`,
          variant: "error",
          message: "fail",
          time: TimeStamp.now(),
        },
        {
          name: "Warning",
          key: `${prefix}-warning`,
          variant: "warning",
          message: "warn",
          time: TimeStamp.now(),
        },
      ]);

      const results = await client.statuses.retrieve({
        key: [`${prefix}-success`, `${prefix}-error`, `${prefix}-warning`],
        variant: "error",
      });

      expect(results).toHaveLength(1);
      expect(results[0].variant).toBe("error");
    });

    it("should filter statuses by multiple variants", async () => {
      const prefix = `variant-multi-${id.create()}`;
      await client.statuses.set([
        {
          name: "Info",
          key: `${prefix}-info`,
          variant: "info",
          message: "info",
          time: TimeStamp.now(),
        },
        {
          name: "Error",
          key: `${prefix}-error`,
          variant: "error",
          message: "error",
          time: TimeStamp.now(),
        },
        {
          name: "Success",
          key: `${prefix}-success`,
          variant: "success",
          message: "success",
          time: TimeStamp.now(),
        },
      ]);

      const results = await client.statuses.retrieve({
        key: [`${prefix}-info`, `${prefix}-error`, `${prefix}-success`],
        variant: ["info", "success"],
      });

      expect(results).toHaveLength(2);
      const variants = results.map((s) => s.variant);
      expect(variants).toContain("info");
      expect(variants).toContain("success");
      expect(variants).not.toContain("error");
    });

    it("should return empty when no statuses match variant", async () => {
      const prefix = `variant-none-${id.create()}`;
      await client.statuses.set({
        name: "Info Only",
        key: `${prefix}-info`,
        variant: "info",
        message: "info",
        time: TimeStamp.now(),
      });

      const results = await client.statuses.retrieve({
        key: [`${prefix}-info`],
        variant: "error",
      });

      expect(results).toHaveLength(0);
    });

    it("should filter statuses by a flat filter", async () => {
      const prefix = `variant-flat-${id.create()}`;
      const keys = [`${prefix}-info`, `${prefix}-error`];
      await client.statuses.set(
        (["info", "error"] as const).map((variant, i) => ({
          name: variant,
          key: keys[i],
          variant,
          message: variant,
          time: TimeStamp.now(),
        })),
      );

      const results = await client.statuses.retrieve({ key: keys, variant: "error" });

      expect(results.map((s) => s.key)).toEqual([keys[1]]);
    });

    it("should return one status for a plain key beside other fields", async () => {
      const key = `one-status-${id.create()}`;
      await client.statuses.set({
        name: "one",
        key,
        variant: "error",
        message: "one",
        time: TimeStamp.now(),
      });
      const retrieved: status.Status = await client.statuses.retrieve({
        key,
        variant: "error",
      });
      expect(retrieved.key).toEqual(key);
      await expect(client.statuses.retrieve({ key, variant: "info" })).rejects.toThrow(
        new NotFoundError(`Found no status where key = "${key}" and variant = "info"`),
      );
    });

    it("should return one status for a plain key and a details schema", async () => {
      const detailsSchema = z.object({ count: z.number() });
      const key = `one-details-${id.create()}`;
      await client.statuses.set<typeof detailsSchema>({
        name: "one",
        key,
        variant: "error",
        message: "one",
        time: TimeStamp.now(),
        details: { count: 3 },
      });
      const retrieved = await client.statuses.retrieve({
        key,
        variant: "error",
        detailsSchema,
      });
      expect(retrieved.details.count).toEqual(3);
      await expect(
        client.statuses.retrieve({ key, variant: "info", detailsSchema }),
      ).rejects.toThrow(
        new NotFoundError(`Found no status where key = "${key}" and variant = "info"`),
      );
    });

    it("should return one status for a key list that sets one", async () => {
      const detailsSchema = z.object({ count: z.number() });
      const key = `one-option-${id.create()}`;
      await client.statuses.set<typeof detailsSchema>({
        name: "one",
        key,
        variant: "error",
        message: "one",
        time: TimeStamp.now(),
        details: { count: 4 },
      });
      const retrieved = await client.statuses.retrieve({
        key: [key],
        one: true,
        detailsSchema,
      });
      expect(retrieved.details.count).toEqual(4);
    });

    it("should filter statuses by a tree of filters", async () => {
      const prefix = `variant-tree-${id.create()}`;
      const keys = [`${prefix}-info`, `${prefix}-error`, `${prefix}-success`];
      await client.statuses.set(
        (["info", "error", "success"] as const).map((variant, i) => ({
          name: variant,
          key: keys[i],
          variant,
          message: variant,
          time: TimeStamp.now(),
        })),
      );

      const results = await client.statuses.retrieve({
        where: { key: { in: keys }, not: { variant: { eq: "error" } } },
      });

      expect(results.map((s) => s.key).sort()).toEqual([keys[0], keys[2]].sort());
    });
  });

  describe("onWrite", () => {
    const createListener = async () => {
      const local = createTestClient();
      onTestFinished(async () => await local.close());
      await local.connect();
      await waitForStreamLive(local.connection);
      const handler =
        vi.fn<(written: status.Status, origin: status.WriteOrigin) => void>();
      onTestFinished(local.statuses.onWrite(handler));
      const keys = () => handler.mock.calls.map(([written]) => written.key);
      return { local, handler, keys };
    };

    const createStatus = async (): Promise<status.Status> =>
      await client.statuses.set({
        key: id.create(),
        name: "onWrite",
        variant: "warning",
        message: "Written",
        time: TimeStamp.now(),
      });

    it("should call the handler with a status another client writes", async () => {
      const { handler, keys } = await createListener();
      const written = await createStatus();
      await expect.poll(keys).toContain(written.key);
      expect(handler).toHaveBeenCalledWith(
        expect.objectContaining({ key: written.key }),
        { local: false },
      );
    });

    it("should call the handler with a local status and mark it local", async () => {
      const { local, handler } = await createListener();
      const stat = status.create({
        key: id.create(),
        name: "onWrite",
        variant: "info",
        message: "Set here",
      });
      local.statuses.setLocal(stat);
      expect(handler).toHaveBeenCalledWith(stat, { local: true });
    });

    it("should skip a status that a retrieve brings into the cache", async () => {
      const fetched = await createStatus();
      const { local, keys } = await createListener();
      await local.statuses.retrieve({ key: fetched.key });
      const later = await createStatus();
      await expect.poll(keys).toContain(later.key);
      expect(keys()).not.toContain(fetched.key);
    });
  });

  describe("status variants", () => {
    it("should support all status variants", async () => {
      const variants: status.Variant[] = [
        "success",
        "info",
        "warning",
        "error",
        "loading",
        "disabled",
      ];

      const statuses = await client.statuses.set(
        variants.map((variant) => ({
          name: `Variant ${variant}`,
          key: `variant-${variant}-${id.create()}`,
          variant,
          message: `Testing ${variant} variant`,
          time: TimeStamp.now(),
        })),
      );

      expect(statuses).toHaveLength(variants.length);
      statuses.forEach((s, i) => {
        expect(s.variant).toBe(variants[i]);
      });
    });
  });
});

describe("fromException", () => {
  const HEADING = "Failed to save task";
  class CustomError extends Error {
    toStatus() {
      return {
        message: "Failed to parse task config",
        description: "the formatted breakdown",
        details: { taskKey: "tk-1" },
      };
    }
  }

  it("should put the heading in the message and the error in the description", () => {
    const s = status.fromException(new Error("boom"), HEADING);
    expect(s.variant).toBe("error");
    expect(s.name).toBe("");
    expect(s.message).toBe(HEADING);
    expect(s.description).toBe("Boom");
    expect(typeof s.details.stack).toBe("string");
    expect(s.details.error).toBeInstanceOf(Error);
  });

  it("should set the name and message from a heading", () => {
    const s = status.fromException(new Error("boom"), {
      message: "Failed to export",
      name: "Main schematic",
    });
    expect(s.name).toBe("Main schematic");
    expect(s.message).toBe("Failed to export");
    expect(s.description).toBe("Boom");
  });

  it("should append the cause chain to the error message", () => {
    const err = new Error("failed to reconcile projects cache", {
      cause: new Error("projects not found", { cause: new Error("query") }),
    });
    const s = status.fromException(err, "Failed to load projects");
    expect(s.message).toBe("Failed to load projects");
    expect(s.description).toBe(
      "Failed to reconcile projects cache: projects not found: query",
    );
  });

  describe("when the Core cannot be reached", () => {
    const unreachable = (cause: Error): Unreachable =>
      new Unreachable({
        message: "Cannot reach Core at localhost:9090",
        hint: "The server may be down, or it may use TLS.",
        cause,
      });
    const TEXT =
      "Cannot reach Core at localhost:9090. The server may be down, or it may use TLS.";

    it.each([
      "Failed to fetch",
      "Load failed",
      "NetworkError when attempting to fetch resource.",
    ])("should leave out the browser text %j and keep the cause", (text) => {
      const err = unreachable(new TypeError(text));
      const s = status.fromException(err, HEADING);
      expect(s.description).toBe(TEXT);
      expect(s.details.error.cause).toHaveProperty("message", text);
    });

    it("should put a cause that says more in its own sentence", () => {
      const s = status.fromException(unreachable(new Error("peer down")), HEADING);
      expect(s.description).toBe(`${TEXT} Peer down`);
    });
  });

  it("should keep the case of a quoted value at the start of the error", () => {
    const s = status.fromException(new Error('"pump" is taken'), HEADING);
    expect(s.description).toBe('"pump" is taken');
  });

  it.each([
    [["name"], "Name: required"],
    [["data_type"], 'Field "data_type": required'],
    [["records", "0", "name"], 'Field "records.0.name": required'],
  ])("should start the text of an error at the path %j with a word", (path, text) => {
    const err = new PathError(path, new Error("required"));
    expect(status.fromException(err, HEADING).description).toBe(text);
  });

  it("should not call the file before a path a field", () => {
    const err = new PathError(["channels", "0"], new Error("required"), {
      prefix: "events.json",
    });
    expect(status.fromException(err, HEADING).description).toBe(
      "events.json: channels.0: required",
    );
  });

  it("should keep the text of a status that a person or a script wrote", () => {
    const written = status.create({
      variant: "error",
      message: "abort",
      description: "pressure over limit",
    });
    const s = status.fromException(status.toError(written), HEADING);
    expect(s.description).toBe("abort. pressure over limit");
  });

  it("should put the heading's description before the error", () => {
    const s = status.fromException(new Error("Disk is full"), {
      message: "Failed to export",
      name: "Main schematic",
      description: "The file was not written. Free some space and export again.",
    });
    expect(s.message).toBe("Failed to export");
    expect(s.description).toBe(
      "The file was not written. Free some space and export again. Disk is full",
    );
  });

  it("should keep the description of a status in the cause chain", () => {
    const cause = status.toError(
      status.create({
        variant: "error",
        message: "Failed to list files",
        description: "/etc/synnax/secrets does not exist.",
      }),
    );
    const err = new Error("Failed to retrieve files", { cause });
    const s = status.fromException(err, "Failed to load files");
    expect(s.description).toBe(
      "Failed to retrieve files: Failed to list files. /etc/synnax/secrets does not exist.",
    );
  });

  it("should end the cause chain at a cause whose status has a description", () => {
    const cause = new CustomError("boom", { cause: new Error("the raw issues") });
    const err = new Error("Failed to retrieve task", { cause });
    const s = status.fromException(err, HEADING);
    expect(s.description).toBe(
      "Failed to retrieve task: Failed to parse task config. the formatted breakdown",
    );
  });

  it("should lead the description with the toStatus() message", () => {
    const s = status.fromException(new CustomError("boom"), HEADING);
    expect(s.message).toBe(HEADING);
    expect(s.description).toBe("Failed to parse task config. the formatted breakdown");
  });

  it("should leave out a toStatus() message that repeats the heading", () => {
    const s = status.fromException(
      new CustomError("boom"),
      "Failed to parse task config",
    );
    expect(s.message).toBe("Failed to parse task config");
    expect(s.description).toBe("the formatted breakdown");
  });

  it("should keep the error text when toStatus() gives no description", () => {
    class MessageOnlyError extends Error {
      toStatus() {
        return { message: "Failed to parse task config" };
      }
    }
    const err = new MessageOnlyError("outer", { cause: new Error("inner") });
    const s = status.fromException(err, HEADING);
    expect(s.message).toBe(HEADING);
    expect(s.description).toBe("Failed to parse task config. Outer: inner");
  });

  it("should leave out an empty toStatus() description", () => {
    class EmptyDescriptionError extends Error {
      toStatus() {
        return { message: "Failed to connect to server", description: "" };
      }
    }
    const s = status.fromException(new EmptyDescriptionError("boom"), HEADING);
    expect(s.description).toBe("Failed to connect to server");
  });

  it("should leave out an empty error message before the cause chain", () => {
    const s = status.fromException(
      new Error("", { cause: new Error("inner") }),
      HEADING,
    );
    expect(s.description).toBe("Inner");
  });

  it("should merge custom toStatus() details with the stack and original error", () => {
    const { details } = status.fromException(new CustomError("boom"), HEADING);
    expect(details.taskKey).toBe("tk-1");
    expect(typeof details.stack).toBe("string");
    expect(details.error).toBeInstanceOf(Error);
  });

  describe("clone safety", () => {
    it("should keep the original error instance when it is cloneable", () => {
      const err = new Error("boom", { cause: new Error("root") });
      expect(status.fromException(err, HEADING).details.error).toBe(err);
    });

    it("should rebuild an error whose cause cannot be cloned", () => {
      const err = new Error("boom", { cause: () => {} });
      err.name = "SocketError";
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored).not.toBe(err);
      expect(stored.message).toBe("boom");
      expect(stored.name).toBe("SocketError");
      expect(stored.stack).toBe(err.stack);
      expect(typeof stored.cause).toBe("string");
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should rebuild an error carrying an un-cloneable own field", () => {
      const err = new Error("boom");
      (err as unknown as { cb: () => void }).cb = () => {};
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored).not.toBe(err);
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should preserve error causes as errors in the rebuilt chain", () => {
      const root = new Error("root", { cause: () => {} });
      const err = new Error("boom", { cause: root });
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored.cause).toBeInstanceOf(Error);
      expect((stored.cause as Error).message).toBe("root");
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should terminate on a cyclic cause chain", () => {
      const err = new Error("boom");
      err.cause = err;
      (err as unknown as { cb: () => void }).cb = () => {};
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored.message).toBe("boom");
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should rebuild an error carrying a throwing enumerable getter", () => {
      const err = new Error("boom");
      Object.defineProperty(err, "trap", {
        enumerable: true,
        get() {
          throw new Error("trapped");
        },
      });
      const stored = status.fromException(err, HEADING).details.error;
      // Passing err to expect would trip the getter while vitest inspects it.
      expect(stored === err).toBe(false);
      expect(stored.message).toBe("boom");
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should rebuild when the cause carries a throwing enumerable getter", () => {
      const cause: Record<string, unknown> = { ok: 1 };
      Object.defineProperty(cause, "trap", {
        enumerable: true,
        get() {
          throw new Error("trapped");
        },
      });
      const err = new Error("boom", { cause });
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored).not.toBe(err);
      expect(typeof stored.cause).toBe("string");
      expect(() => structuredClone(stored)).not.toThrow();
    });

    it("should rebuild conservatively when the clone check budget is exhausted", () => {
      const wide: Record<string, number> = {};
      for (let i = 0; i < 100; i++) wide[`k${i}`] = i;
      const err = new Error("boom", { cause: wide });
      const stored = status.fromException(err, HEADING).details.error;
      expect(stored).not.toBe(err);
      expect(() => structuredClone(stored)).not.toThrow();
    });
  });
});

describe("toError", () => {
  const STATUS = status.create({
    variant: "error",
    message: "Failed to connect to server",
    description: "Connection refused",
  });

  it("should take its message from the status", () => {
    expect(status.toError(STATUS).message).toBe("Failed to connect to server");
  });

  it("should keep the status as its cause", () => {
    expect(status.toError(STATUS).cause).toBe(STATUS);
  });

  it("should take a crude status", () => {
    const err = status.toError({ variant: "error", message: "failed" });
    expect(err.toStatus()).toEqual({ message: "failed", description: "" });
  });

  it("should take a crude status with inline details", () => {
    const inner = new TypeError("bad");
    const err = status.toError({
      variant: "error",
      message: "failed",
      details: { error: inner },
    });
    expect(err.name).toBe("TypeError");
  });

  it("should give back the status message and description from toStatus", () => {
    expect(status.toError(STATUS).toStatus()).toEqual({
      message: "Failed to connect to server",
      description: "Connection refused",
    });
  });

  it("should take the name and stack of the error inside an exception status", () => {
    const inner = new TypeError("boom");
    const err = status.toError(status.fromException(inner, "Failed to load"));
    expect(err.name).toBe("TypeError");
    expect(err.stack).toBe(inner.stack);
  });

  it("should keep the default name for a status with no inner error", () => {
    expect(status.toError(STATUS).name).toBe("Error");
  });
});

describe("worst", () => {
  const of = (variant: status.Variant): { variant: status.Variant } => ({ variant });

  it("should return the most severe status", () => {
    const error = of("error");
    expect(status.worst(of("warning"), error, of("success"))).toBe(error);
  });

  it("should return the first of equally severe statuses", () => {
    const first = of("error");
    expect(status.worst(first, of("error"))).toBe(first);
  });

  it("should skip null and undefined statuses", () => {
    const loading = of("loading");
    expect(status.worst(null, loading, undefined)).toBe(loading);
    expect(status.worst(null, undefined)).toBeUndefined();
  });
});

describe("keepVariants", () => {
  it("should return undefined when variant is null", () => {
    expect(status.keepVariants(undefined, "success")).toBeUndefined();
  });

  it("should return undefined when variant is not in keep list", () => {
    expect(status.keepVariants("error", "success")).toBeUndefined();
    expect(status.keepVariants("error", ["success", "info"])).toBeUndefined();
  });

  it("should return variant when it matches single keep variant", () => {
    expect(status.keepVariants("success", "success")).toBe("success");
  });

  it("should return variant when it is in keep array", () => {
    expect(status.keepVariants("success", ["success", "info"])).toBe("success");
    expect(status.keepVariants("info", ["success", "info"])).toBe("info");
  });

  it("should return undefined when keep is empty array", () => {
    expect(status.keepVariants("success", [])).toBeUndefined();
  });
});

describe("removeVariants", () => {
  it("should return undefined when variant is null", () => {
    expect(status.removeVariants(undefined, "success")).toBeUndefined();
  });

  it("should return undefined when variant matches single remove variant", () => {
    expect(status.removeVariants("success", "success")).toBeUndefined();
  });

  it("should return undefined when variant is in remove array", () => {
    expect(status.removeVariants("success", ["success", "error"])).toBeUndefined();
    expect(status.removeVariants("error", ["success", "error"])).toBeUndefined();
  });

  it("should return variant when it does not match single remove variant", () => {
    expect(status.removeVariants("success", "error")).toBe("success");
  });

  it("should return variant when it is not in remove array", () => {
    expect(status.removeVariants("warning", ["success", "error"])).toBe("warning");
    expect(status.removeVariants("info", ["success", "error"])).toBe("info");
  });

  it("should return variant when remove is empty array", () => {
    expect(status.removeVariants("success", [])).toBe("success");
  });
});

describe("detailsOf", () => {
  it("should read the details of a crude status", () => {
    expect(
      status.detailsOf({ variant: "error", message: "failed", details: { a: 1 } }),
    ).toEqual({ a: 1 });
  });
});

describe("toString", () => {
  it("should render a crude status with inline details", () => {
    expect(
      status.toString({ variant: "error", message: "failed", details: { code: 7 } }),
    ).toBe('ERROR: failed\n\nDetails:\n{\n  "code": 7\n}');
  });

  it("should render the timestamp of a status that has one", () => {
    const time = TimeStamp.seconds(5);
    const s = status.create({ variant: "info", message: "connected", time });
    expect(status.toString(s, { includeTimestamp: true })).toBe(
      `INFO: connected (${time.toString("dateTime", "local")})`,
    );
  });

  it("should render a crude status with no timestamp", () => {
    expect(
      status.toString(
        { variant: "error", message: "failed to start" },
        { includeTimestamp: true },
      ),
    ).toBe("ERROR: failed to start");
  });

  it("should render the variant, name, and message as the header", () => {
    const s = status.create({
      variant: "error",
      name: "Task",
      message: "failed to start",
    });
    expect(status.toString(s)).toBe("ERROR [Task]: failed to start");
  });

  it("should omit the description when the status carries an empty one", () => {
    const s = status.create({ variant: "info", message: "connected" });
    expect(status.toString(s)).toBe("INFO: connected");
  });

  it("should render a description when the status carries one", () => {
    const s = status.create({
      variant: "error",
      message: "failed to start",
      description: "channel is not writable",
    });
    expect(status.toString(s)).toBe(
      "ERROR: failed to start\n\nDescription: channel is not writable",
    );
  });

  describe("cache", () => {
    it("should report a status that another client deletes", async () => {
      const created = await client.statuses.set({
        variant: "info",
        message: "on-delete",
      });
      const other = createTestClient();
      await other.statuses.retrieve(created.key);
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.statuses.onDelete((key) => deleted.push(key));
      await client.statuses.delete(created.key);
      await expect.poll(() => deleted).toContain(created.key);
      stop();
    });
  });
});
