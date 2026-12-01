// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { policy } from "@/access/policy";
import { role } from "@/access/role";
import { AccessDeniedError, NotFoundError } from "@/index";
import { query } from "@/query";
import {
  createEmptyRole,
  createTestClient,
  createTestClientWithPolicy,
  expectDeleted,
  expectLive,
} from "@/testutil";
import { user } from "@/user";

const client = createTestClient();

// The role that holds every policy these specs create.
let owner: role.Role;
beforeAll(async () => {
  owner = await client.access.roles.create({ name: `policy-spec-${id.create()}` });
});

describe("policy", () => {
  describe("retrieve", () => {
    it("should retrieve the policies of a subject's roles", async () => {
      const r = await client.access.roles.create({ name: "holder", description: "" });
      const [held, other] = await client.access.policies.create([
        { role: r.key, name: "held", objects: [], actions: ["retrieve"] },
        { role: owner.key, name: "other", objects: [], actions: ["retrieve"] },
      ]);
      const u = await client.users.create({
        name: "test",
        role: r.key,
      });
      const subjects = [user.resourceID(u.key)];
      const key = { in: [held.key, other.key] };
      const matched = await client.access.policies.retrieve({ subjects, key });
      expect(matched.map((p) => p.key)).toEqual([held.key]);
      const unmatched = await client.access.policies.retrieve({
        not: { subjects },
        key,
      });
      expect(unmatched.map((p) => p.key)).toEqual([other.key]);
    });

    it("should filter by internal flag when retrieving policies", async () => {
      const created = await client.access.policies.create({
        role: owner.key,
        name: "test-non-internal",
        objects: [],
        actions: ["retrieve"],
      });

      // Retrieve only internal policies (built-in system policies)
      const internalPolicies = await client.access.policies.retrieve({
        internal: true,
      });
      expect(internalPolicies.length).toBeGreaterThan(0);
      expect(internalPolicies.every((p) => p.internal === true)).toBe(true);
      expect(internalPolicies.find((p) => p.key === created.key)).toBeUndefined();

      const nonInternalPolicies = await client.access.policies.retrieve({
        internal: false,
      });
      expect(nonInternalPolicies.every((p) => p.internal !== true)).toBe(true);
      expect(nonInternalPolicies.find((p) => p.key === created.key)).toBeDefined();
    });
  });

  describe("roles", () => {
    it("should retrieve the policies of a role", async () => {
      const r = await client.access.roles.create({ name: `role-${id.create()}` });
      const held = await client.access.policies.create({
        role: r.key,
        name: "held",
        objects: [],
        actions: ["retrieve"],
      });
      const res = await client.access.policies.retrieve({ roles: [r.key] });
      expect(res.map((p) => p.key)).toEqual([held.key]);
    });

    it("should refuse a policy whose role does not exist", async () => {
      await expect(
        client.access.policies.create({
          role: uuid.create(),
          name: "orphan",
          objects: [],
          actions: ["retrieve"],
        }),
      ).rejects.toThrow("does not exist");
    });
  });

  describe("rename", () => {
    it("should send a rename made during the create after the create", async () => {
      const key = uuid.create();
      const fetch = globalThis.fetch;
      const sending = Promise.withResolvers<void>();
      // Holds the create back so the rename would reach the Core first.
      const spy = vi
        .spyOn(globalThis, "fetch")
        .mockImplementation(async (input, init) => {
          if (typeof input === "string" && input.endsWith("/access/policy/create")) {
            sending.resolve();
            await sleep.sleep(TimeSpan.milliseconds(200));
          }
          return await fetch(input, init);
        });
      try {
        const created = client.access.policies.create({
          key,
          role: owner.key,
          name: `qry-${id.create()}`,
          objects: [],
          actions: ["retrieve"],
        });
        await sending.promise;
        const renamed = client.access.policies.rename(key, "renamed");
        await created;
        await renamed;
      } finally {
        spy.mockRestore();
      }
      const stored = await createTestClient().access.policies.retrieve(key);
      expect(stored.name).toBe("renamed");
    });

    it("should rename the policy", async () => {
      const p = await createPolicy();
      const name = `renamed-${id.create()}`;
      await client.access.policies.rename(p.key, name);
      const stored = await createTestClient().access.policies.retrieve(p.key);
      expect(stored.name).toBe(name);
    });
  });

  describe("dispatch", () => {
    it("should apply the action to the policy", async () => {
      const p = await createPolicy();
      await client.access.policies.dispatch(
        p.key,
        policy.set({ path: ["actions"], value: ["retrieve", "update"] }),
      );
      const stored = await createTestClient().access.policies.retrieve(p.key);
      expect(stored.actions).toEqual(["retrieve", "update"]);
    });
  });

  describe("access control", () => {
    it("should deny access when no matching policy exists", async () => {
      // Create a user with no policy for retrieving policies
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [],
        actions: [],
      });
      const randomPolicy = await client.access.policies.create({
        role: owner.key,
        name: "test",
        objects: [],
        actions: ["retrieve"],
      });
      await expect(
        userClient.access.policies.retrieve(randomPolicy.key),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to retrieve policies with the correct policy", async () => {
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [policy.resourceID("")],
        actions: ["retrieve"],
      });
      const randomPolicy = await client.access.policies.create({
        role: owner.key,
        name: "test",
        objects: [],
        actions: ["retrieve"],
      });
      const retrieved = await userClient.access.policies.retrieve(randomPolicy.key);
      expect(retrieved.key).toBe(randomPolicy.key);
      expect(retrieved.name).toBe(randomPolicy.name);
      expect(retrieved.objects).toEqual(randomPolicy.objects);
      expect(retrieved.actions).toEqual(randomPolicy.actions);
    });

    it("should allow the caller to create policies on a role it can update", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        { name: "test", objects: [policy.resourceID("")], actions: ["create"] },
        { name: "role", objects: [role.resourceID(owner.key)], actions: ["update"] },
      ]);
      await userClient.access.policies.create({
        role: owner.key,
        name: "test",
        objects: [],
        actions: ["retrieve"],
      });
    });

    it("should deny access when no create policy exists", async () => {
      // Create a user with no create policy for policies
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [policy.resourceID("")],
        actions: ["retrieve"],
      });
      await expect(
        userClient.access.policies.create({
          role: owner.key,
          name: "test",
          objects: [],
          actions: ["retrieve"],
        }),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });

    it("should allow the caller to delete policies on a role it can update", async () => {
      const userClient = await createTestClientWithPolicy(client, [
        {
          name: "test",
          objects: [policy.resourceID("")],
          actions: ["delete", "retrieve"],
        },
        { name: "role", objects: [role.resourceID(owner.key)], actions: ["update"] },
      ]);
      const randomPolicy = await client.access.policies.create({
        role: owner.key,
        name: "test",
        objects: [],
        actions: ["retrieve"],
      });
      await userClient.access.policies.delete(randomPolicy.key);
      await expect(
        userClient.access.policies.retrieve(randomPolicy.key),
      ).rejects.toThrow(NotFoundError);
    });

    it("should deny access when no delete policy exists", async () => {
      // Create a user with no delete policy for policies
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [policy.resourceID("")],
        actions: ["retrieve"],
      });
      const randomPolicy = await client.access.policies.create({
        role: owner.key,
        name: "test",
        objects: [],
        actions: ["retrieve"],
      });
      await expect(
        userClient.access.policies.delete(randomPolicy.key),
      ).rejects.toSatisfy(AccessDeniedError.matches);
    });
  });
});

// A second client with its own cache: its writes reach the first client only
// through the cluster's change streams, never through a shared cache.
const remote = createTestClient();

const createPolicy = async (c = client) =>
  await c.access.policies.create({
    role: owner.key,
    name: `qry-${id.create()}`,
    objects: [],
    actions: ["retrieve"],
  });

describe("cached reads", () => {
  // Changes made while the stream is still opening are lost (epoch
  // reconciliation repairs them in production); open it up front so remote
  // writes in these specs are always observed.
  beforeAll(async () => await client.connect());

  describe("retrieve", () => {
    it("reflects remote changes on an unsubscribed repeat retrieve", async () => {
      const p = await createPolicy();
      const first = await client.access.policies.retrieve(p.key);
      expect(first.name).toEqual(p.name);
      const renamed = `qry-renamed-${id.create()}`;
      await remote.access.policies.rename(p.key, renamed);
      // Unsubscribed queries hold no frozen answer: repeat retrieves refetch
      // and converge on the remote change once it streams in.
      await expect
        .poll(async () => (await client.access.policies.retrieve(p.key)).name)
        .toBe(renamed);
    });

    it("preserves key order across cached and fetched entries", async () => {
      const a = await createPolicy();
      const b = await createPolicy();
      await client.access.policies.retrieve(b.key);
      const res = await client.access.policies.retrieve([a.key, b.key]);
      expect(res.map((p) => p.key)).toEqual([a.key, b.key]);
    });
  });

  describe("getCached", () => {
    it("serves a key query straight from the record written by create", async () => {
      const p = await createPolicy();
      const cached = expectLive(client.access.policies.watch(p.key).getCached());
      expect(cached.name).toEqual(p.name);
    });
  });

  describe("onChange", () => {
    it("delivers a remote rename to a subscribed single query", async () => {
      const p = await createPolicy();
      const handler = vi.fn();
      const off = client.access.policies.watch(p.key).onChange(handler);
      try {
        await client.access.policies.retrieve(p.key);
        const renamed = `qry-renamed-${id.create()}`;
        await remote.access.policies.rename(p.key, renamed);
        await expect
          .poll(() => {
            const cached = client.access.policies.watch(p.key).getCached();
            return query.isLive(cached) && cached.name === renamed;
          })
          .toBe(true);
        expect(handler).toHaveBeenCalled();
      } finally {
        off();
      }
    });

    it("refetches the policies of a user whose role changes", async () => {
      const p = await createPolicy();
      const empty = await createEmptyRole(client);
      const u = await client.users.create({
        name: "test",
        role: empty.key,
      });
      const subject = user.resourceID(u.key);
      const list = client.access.policies.watch({ where: { subjects: [subject] } });
      const off = list.onChange(() => {});
      try {
        expect((await list.retrieve()).records).toEqual([]);
        await remote.users.setRole(u.key, owner.key);
        await expect
          .poll(() => list.getCached()?.records.some(({ key }) => key === p.key))
          .toBe(true);
      } finally {
        off();
      }
    });

    it("delivers a remote delete as a deleted result carrying the corpse", async () => {
      const p = await createPolicy();
      const results: Array<query.Cached<policy.Policy> | undefined> = [];
      const off = client.access.policies.watch(p.key).onChange((r) => results.push(r));
      try {
        await client.access.policies.retrieve(p.key);
        await remote.access.policies.delete(p.key);
        await expect
          .poll(() =>
            query.Deleted.matches(client.access.policies.watch(p.key).getCached()),
          )
          .toBe(true);
        const last = expectDeleted(results.at(-1));
        expect(last.corpse.name).toEqual(p.name);
        await expect(client.access.policies.retrieve(p.key)).rejects.toThrow("deleted");
      } finally {
        off();
      }
    });
  });
});
