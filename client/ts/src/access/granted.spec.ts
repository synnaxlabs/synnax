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

import type { access } from "@/access";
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
    const { grantee } = await createSubjectWithPolicy({
      name: id.create(),
      objects: [ranger.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    expect(await client.access.granted.retrieve(grantee, RETRIEVE_RANGES)).toBe(true);
    expect(
      await client.access.granted.retrieve(grantee, {
        objects: ranger.TYPE_RESOURCE_ID,
        action: "delete",
      }),
    ).toBe(false);
  });

  it("answers for a user whose role cannot retrieve policies", async () => {
    const userClient = await createTestClientWithPolicy(client, {
      name: id.create(),
      objects: [ranger.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    const grantee = await userClient.users.current.retrieve();
    expect(await userClient.access.granted.retrieve(grantee, RETRIEVE_RANGES)).toBe(
      true,
    );
  });

  it("answers each grantee of one role on its own", async () => {
    const { grantee: first, role } = await createSubjectWithPolicy({
      name: id.create(),
      objects: [ranger.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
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
    const { grantee, policy: p } = await createSubjectWithPolicy({
      name: id.create(),
      objects: [ranger.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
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
    } = await createSubjectWithPolicy({
      name: id.create(),
      objects: [ranger.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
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
