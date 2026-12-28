// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { access } from "@/access";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { AccessDeniedError } from "@/index";
import { ranger } from "@/ranger";
import {
  createTestClient,
  createTestClientWithPolicy,
  type TestPolicy,
  waitForStreamLive,
} from "@/testutil";
import { user } from "@/user";

const client = createTestClient();

const RETRIEVE_RANGES: access.GrantedQuery = {
  objects: ranger.TYPE_RESOURCE_ID,
  action: "retrieve",
};

// createRangesPolicy returns a new policy that allows a retrieve of ranges.
const createRangesPolicy = (): TestPolicy => ({
  name: id.create(),
  objects: [ranger.TYPE_RESOURCE_ID],
  actions: ["retrieve"],
});

const createSubjectWithPolicy = async (pol: TestPolicy) => {
  const r = await client.access.roles.create({
    name: id.create(),
    description: "test",
  });
  const p = await client.access.policies.create({ ...pol, role: r.key });
  const u = await client.users.create({
    name: "test",
    role: r.key,
  });
  return { grantee: u, policy: p, role: r };
};

describe("Granted", () => {
  it("answers a fetched question", async () => {
    const { grantee } = await createSubjectWithPolicy(createRangesPolicy());
    expect(await client.access.granted.retrieve(grantee, RETRIEVE_RANGES)).toBe(true);
    expect(
      await client.access.granted.retrieve(grantee, {
        objects: ranger.TYPE_RESOURCE_ID,
        action: "delete",
      }),
    ).toBe(false);
  });

  it("answers for a user whose role cannot retrieve policies", async () => {
    const userClient = await createTestClientWithPolicy(client, createRangesPolicy());
    const grantee = await userClient.users.current.retrieve();
    expect(await userClient.access.granted.retrieve(grantee, RETRIEVE_RANGES)).toBe(
      true,
    );
  });

  it("answers for the caller from the scope that narrows its session", async () => {
    const grantee = await client.users.current.retrieve();
    const deleteRanges: access.GrantedQuery = { ...RETRIEVE_RANGES, action: "delete" };
    expect(await client.access.granted.retrieve(grantee, deleteRanges)).toBe(true);
    const narrowed = new access.Granted({
      policies: client.access.policies,
      caller: () => client.auth.subject,
      scope: () => ({
        name: "Alice",
        permissions: [{ types: ["range"], actions: ["retrieve"] }],
      }),
    });
    expect(await narrowed.retrieve(grantee, RETRIEVE_RANGES)).toBe(true);
    expect(await narrowed.retrieve(grantee, deleteRanges)).toBe(false);
    const { grantee: other } = await createSubjectWithPolicy(createRangesPolicy());
    expect(await narrowed.retrieve(other, RETRIEVE_RANGES)).toBe(true);
  });

  it("throws for a user of another role when the caller cannot retrieve every policy", async () => {
    const userClient = await createTestClientWithPolicy(client, createRangesPolicy());
    const { grantee: other } = await createSubjectWithPolicy(createRangesPolicy());
    await expect(
      userClient.access.granted.retrieve(other, RETRIEVE_RANGES),
    ).rejects.toSatisfy(AccessDeniedError.matches);
    const live = userClient.access.granted.watch(other, RETRIEVE_RANGES);
    await expect(live.retrieve()).rejects.toSatisfy(AccessDeniedError.matches);
    expect(live.getCached()).toBeUndefined();
  });

  it("answers once the caller gains permission to retrieve policies", async () => {
    const userClient = await createTestClientWithPolicy(client, {
      ...createRangesPolicy(),
      // The caller hears of the grant on its change stream.
      objects: [
        ranger.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
        framer.TYPE_RESOURCE_ID,
      ],
    });
    const { grantee: other } = await createSubjectWithPolicy(createRangesPolicy());
    await expect(
      userClient.access.granted.retrieve(other, RETRIEVE_RANGES),
    ).rejects.toSatisfy(AccessDeniedError.matches);
    const handler = vi.fn();
    const stop = userClient.access.granted
      .watch(other, RETRIEVE_RANGES)
      .onChange(handler);
    await waitForStreamLive(userClient.connection);
    const { role } = await userClient.users.current.retrieve();
    const grant = await client.access.policies.create({
      role,
      name: id.create(),
      objects: [access.policy.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    await expect.poll(() => handler.mock.lastCall?.[0], { timeout: 5000 }).toBe(true);
    expect(await userClient.access.granted.retrieve(other, RETRIEVE_RANGES)).toBe(true);
    await client.access.policies.delete(grant.key);
    await expect
      .poll(
        async () =>
          await userClient.access.granted.retrieve(other, RETRIEVE_RANGES).then(
            () => "answered",
            (e: unknown) => AccessDeniedError.matches(e),
          ),
        { timeout: 5000 },
      )
      .toBe(true);
    stop();
  });

  it("answers for a user of the caller's role", async () => {
    const userClient = await createTestClientWithPolicy(client, createRangesPolicy());
    const { role } = await userClient.users.current.retrieve();
    const coworker = await client.users.create({ name: "test", role });
    expect(await userClient.access.granted.retrieve(coworker, RETRIEVE_RANGES)).toBe(
      true,
    );
    const live = userClient.access.granted.watch(coworker, RETRIEVE_RANGES);
    expect(await live.retrieve()).toBe(true);
    expect(live.getCached()).toBe(true);
  });

  it("answers each grantee of one role on its own", async () => {
    const { grantee: first, role } =
      await createSubjectWithPolicy(createRangesPolicy());
    const second = await client.users.create({ name: "test", role: role.key });
    const q: access.GrantedQuery = {
      objects: user.resourceID(first.key),
      action: "retrieve",
    };
    const stop = client.access.granted.watch(first, q).onChange(() => {});
    await client.access.granted.retrieve(first, q);
    expect(client.access.granted.watch(first, q).getCached()).toBe(true);
    expect(client.access.granted.watch(second, q).getCached()).toBe(false);
    stop();
  });

  it("re-evaluates the verdict when a policy is removed", async () => {
    const { grantee, policy: p } = await createSubjectWithPolicy(createRangesPolicy());
    const q = { ...RETRIEVE_RANGES };
    const stop = client.access.granted.watch(grantee, q).onChange(() => {});
    await client.access.policies.watch({ roles: [grantee.role] }).retrieve();
    await expect
      .poll(() => client.access.granted.watch(grantee, q).getCached(), {
        timeout: 5000,
      })
      .toBe(true);
    await waitForStreamLive(client.connection);
    await client.access.policies.delete(p.key);
    await expect
      .poll(() => client.access.granted.watch(grantee, q).getCached(), {
        timeout: 5000,
      })
      .toBe(false);
    stop();
  });

  it("notifies only when the verdict flips", async () => {
    const {
      grantee,
      policy: p,
      role: r,
    } = await createSubjectWithPolicy(createRangesPolicy());
    const handler = vi.fn();
    const stop = client.access.granted
      .watch(grantee, RETRIEVE_RANGES)
      .onChange(handler);
    await client.access.policies.watch({ roles: [grantee.role] }).retrieve();
    await expect
      .poll(() => handler.mock.calls.length, { timeout: 5000 })
      .toBeGreaterThan(0);
    expect(handler).toHaveBeenLastCalledWith(true);
    const settled = handler.mock.calls.length;
    await waitForStreamLive(client.connection);
    // Policy churn that cannot change the answer must not reach the handler.
    await client.access.policies.create({
      role: r.key,
      name: id.create(),
      objects: [user.TYPE_RESOURCE_ID],
      actions: ["create"],
    });
    await sleep.sleep(TimeSpan.milliseconds(500));
    expect(handler.mock.calls.length).toBe(settled);
    await client.access.policies.delete(p.key);
    await expect.poll(() => handler.mock.lastCall?.[0], { timeout: 5000 }).toBe(false);
    stop();
  });
});
