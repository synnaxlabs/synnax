// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  framer,
  InvalidCredentialsError,
  label,
  query,
  rack,
  ranger,
  type resource,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  createTestUser,
} from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { assert, beforeEach, describe, expect, it, vi } from "vitest";

import { Access } from "@/access";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderHookSuspended,
} from "@/testutil";

const cachedPoliciesOf = (c: Synnax): access.policy.Policy[] => {
  const u = c.users.current.watch().getCached();
  assert(query.isLive(u), "client has no signed-in user");
  return c.access.policies.watch({ roles: [u.role] }).getCached()?.records ?? [];
};

const waitForValue = async (result: { current: unknown }, value: boolean) =>
  await waitFor(() => {
    expect(result.current).toBe(value);
  });

describe("Access Queries", () => {
  const client = createTestClient();

  const baseObjects: resource.ID[] = [
    channel.TYPE_RESOURCE_ID,
    framer.TYPE_RESOURCE_ID,
    user.TYPE_RESOURCE_ID,
    access.role.TYPE_RESOURCE_ID,
    access.policy.TYPE_RESOURCE_ID,
  ];

  /** Creates a client whose role holds a policy on the objects and the base objects. */
  const createUserClient = async (
    objects: resource.ID[],
    actions: access.Action[] = ["retrieve"],
    name: string = id.create(),
  ): Promise<Synnax> =>
    await createTestClientWithPolicy(client, {
      name,
      objects: [...objects, ...baseObjects],
      actions,
    });

  const renderRangeGranted = async (userClient: Synnax) =>
    renderHook(
      () => Access.useGranted({ objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" }),
      { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
    );

  describe("useGranted", () => {
    it("should return true when the user has the appropriate permissions", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const { result } = await renderRangeGranted(userClient);
      await waitForValue(result, true);
    });

    it("should return false when the user does not have the appropriate permissions", async () => {
      const userClient = await createUserClient([]);
      const { result } = await renderRangeGranted(userClient);
      await waitForValue(result, false);
    });

    it("should correctly cache the users permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve"],
        policyName,
      );
      const { result } = await renderRangeGranted(userClient);
      await waitForValue(result, true);
      expect(result.current).toBe(true);
      const policies = cachedPoliciesOf(userClient).filter(
        (p) => p.name === policyName,
      );
      expect(policies.length).toBe(1);
      expect(policies[0].name).toBe(policyName);
    });

    it("should re-evaluate the grant when a policy is removed, without a remount", async () => {
      const username = id.create();
      const r = await client.access.roles.create({
        name: id.create(),
        description: "test",
      });
      const p = await client.access.policies.create({
        role: r.key,
        name: id.create(),
        objects: [ranger.TYPE_RESOURCE_ID, ...baseObjects],
        actions: ["retrieve"],
      });
      await createTestUser(client, {
        role: r.key,
        username,
        name: "test test",
      });
      const userClient = createTestClient({ username, password: "test" });
      const { result } = await renderRangeGranted(userClient);
      await waitForValue(result, true);
      await client.access.policies.delete(p.key);
      await waitForValue(result, false);
    });

    describe("before the client knows its user", () => {
      let username: string;
      let role: access.role.Role;
      let rangePolicy: access.policy.Policy;
      beforeEach(async () => {
        username = id.create();
        role = await client.access.roles.create({
          name: id.create(),
          description: "test",
        });
        await client.access.policies.create({
          role: role.key,
          name: id.create(),
          objects: baseObjects,
          actions: ["retrieve"],
        });
        rangePolicy = await client.access.policies.create({
          role: role.key,
          name: id.create(),
          objects: [ranger.TYPE_RESOURCE_ID],
          actions: ["retrieve"],
        });
        await createTestUser(client, {
          role: role.key,
          username,
          name: "test test",
        });
      });

      const renderGranted = (userClient: Synnax) =>
        renderHook(
          () =>
            Access.useGranted({ objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" }),
          { wrapper: createSynnaxWrapper({ client: userClient }) },
        );

      it("should re-evaluate the grant when mounted before the first login", async () => {
        const userClient = createTestClient({ username, password: "test" });
        expect(userClient.users.current.watch().getCached()).toBeUndefined();
        const { result } = renderGranted(userClient);
        await waitForValue(result, true);
        await client.access.policies.delete(rangePolicy.key);
        await waitForValue(result, false);
      });

      it("should re-evaluate the grant when mounted during a login with new credentials", async () => {
        const userClient = createTestClient({ username, password: "test" });
        await userClient.connect();
        userClient.reauthenticate({ username, password: "test" });
        expect(userClient.users.current.watch().getCached()).toBeUndefined();
        const { result } = renderGranted(userClient);
        await waitForValue(result, true);
        await client.access.policies.delete(rangePolicy.key);
        await waitForValue(result, false);
      });

      it("should re-evaluate the grant after a failed login", async () => {
        await client.access.policies.delete(rangePolicy.key);
        const userClient = createTestClient({ username, password: "wrong" });
        const { result } = renderGranted(userClient);
        await expect(userClient.connect()).rejects.toThrow(InvalidCredentialsError);
        userClient.reauthenticate({ username, password: "test" });
        await userClient.connect();
        await client.access.policies.create({
          role: role.key,
          name: id.create(),
          objects: [ranger.TYPE_RESOURCE_ID],
          actions: ["retrieve"],
        });
        await waitForValue(result, true);
      });
    });

    it("should pass an identity-stable query to the client on every render", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const spy = vi.spyOn(userClient.access.granted, "watch");
      const { result, rerender } = await renderRangeGranted(userClient);
      await waitForValue(result, true);
      rerender();
      rerender();
      // One query object across every read is what keys the client's verdict
      // memo; a fresh object per render would evaluate the policies each time.
      const queries = new Set(spy.mock.calls.map((call) => call[1]));
      expect(queries.size).toBe(1);
      spy.mockRestore();
    });

    it("should handle multiple objects correctly", async () => {
      const userClient = await createUserClient([
        ranger.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
      ]);
      const { result } = renderHook(
        () =>
          Access.useGranted({
            objects: [ranger.TYPE_RESOURCE_ID, channel.TYPE_RESOURCE_ID],
            action: "retrieve",
          }),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });
  });

  describe("isGranted", () => {
    it("should return true when the user has the appropriate permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve"],
        policyName,
      );
      const { result: grantedResult } = await renderRangeGranted(userClient);
      await waitForValue(grantedResult, true);
      const result = Access.isGranted({
        client: userClient,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" },
      });
      expect(result).toBe(true);
    });

    it("should return false when the user does not have the appropriate permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient([], ["retrieve"], policyName);
      const { result: grantedResult } = await renderRangeGranted(userClient);
      await waitForValue(grantedResult, false);
      const result = Access.isGranted({
        client: userClient,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" },
      });
      expect(result).toBe(false);
    });

    it("should return false when client is null", () => {
      const result = Access.isGranted({
        client: null,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" },
      });
      expect(result).toBe(false);
    });

    it("should use cached policies", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "create"],
        policyName,
      );
      const { result: grantedResult } = await renderRangeGranted(userClient);
      await waitForValue(grantedResult, true);
      const policies = cachedPoliciesOf(userClient).filter(
        (p) => p.name === policyName,
      );
      expect(policies.length).toBe(1);
      const resultRetrieve = Access.isGranted({
        client: userClient,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "retrieve" },
      });
      expect(resultRetrieve).toBe(true);
      const resultCreate = Access.isGranted({
        client: userClient,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "create" },
      });
      expect(resultCreate).toBe(true);
      const resultDelete = Access.isGranted({
        client: userClient,
        query: { objects: ranger.TYPE_RESOURCE_ID, action: "delete" },
      });
      expect(resultDelete).toBe(false);
    });
  });

  describe("useViewGranted", () => {
    it("should return true when user has retrieve permission", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const { result } = await renderHookSuspended(
        () => Access.useRetrieveGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });

    it("should return false when user lacks retrieve permission", async () => {
      const userClient = await createUserClient([]);
      const { result } = await renderHookSuspended(
        () => Access.useRetrieveGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, false);
    });

    it("should handle multiple resource IDs", async () => {
      const userClient = await createUserClient([
        ranger.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
      ]);
      const { result } = await renderHookSuspended(
        () =>
          Access.useRetrieveGranted([
            ranger.TYPE_RESOURCE_ID,
            channel.TYPE_RESOURCE_ID,
          ]),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });
  });

  describe("useUpdateGranted", () => {
    it("should return true when user has retrieve and update permissions", async () => {
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "update", "create"],
      );
      const { result } = renderHook(
        () => Access.useUpdateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });

    it("should return false when user only has retrieve permission", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const { result } = renderHook(
        () => Access.useUpdateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, false);
    });
  });

  describe("useUpdateDenied", () => {
    // The client has not logged in at the first render, so the grant is still loading.
    const recordRenders = (
      userClient: Synnax,
    ): { granted: boolean; denied: boolean }[] => {
      const seen: { granted: boolean; denied: boolean }[] = [];
      renderHook(
        () => {
          const granted = Access.useUpdateGranted(ranger.TYPE_RESOURCE_ID);
          const denied = Access.useUpdateDenied(ranger.TYPE_RESOURCE_ID);
          seen.push({ granted, denied });
        },
        { wrapper: createSynnaxWrapper({ client: userClient }) },
      );
      return seen;
    };

    const createLoggedOutClient = async (actions: access.Action[]): Promise<Synnax> => {
      const username = id.create();
      const role = await client.access.roles.create({
        name: id.create(),
        description: "test",
      });
      await client.access.policies.create({
        role: role.key,
        name: id.create(),
        objects: [ranger.TYPE_RESOURCE_ID, ...baseObjects],
        actions,
      });
      await createTestUser(client, { role: role.key, username, name: "test test" });
      return createTestClient({ username, password: "test" });
    };

    it("should return true only after the grant loads as a denial", async () => {
      const seen = recordRenders(await createLoggedOutClient(["retrieve"]));
      expect(seen[0].denied).toBe(false);
      await waitFor(() => expect(seen.at(-1)?.denied).toBe(true));
    });

    it("should never return true for a user who can update", async () => {
      const seen = recordRenders(await createLoggedOutClient(["retrieve", "update"]));
      await waitFor(() => expect(seen.at(-1)?.granted).toBe(true));
      expect(seen.some(({ denied }) => denied)).toBe(false);
    });
  });

  describe("useUpdatable", () => {
    it("should keep only the resources the user can update, as the grants change", async () => {
      const username = id.create();
      const r = await client.access.roles.create({
        name: id.create(),
        description: "test",
      });
      await client.access.policies.create({
        role: r.key,
        name: id.create(),
        objects: [ranger.TYPE_RESOURCE_ID, ...baseObjects],
        actions: ["retrieve", "update"],
      });
      const labels = await client.access.policies.create({
        role: r.key,
        name: id.create(),
        objects: [label.TYPE_RESOURCE_ID],
        actions: ["retrieve", "update"],
      });
      await createTestUser(client, {
        role: r.key,
        username,
        name: "test test",
      });
      const userClient = createTestClient({ username, password: "test" });
      const ids = [
        ranger.TYPE_RESOURCE_ID,
        label.TYPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
      ];
      const { result } = renderHook(() => Access.useUpdatable(ids), {
        wrapper: await createAsyncSynnaxWrapper({ client: userClient }),
      });
      await waitFor(() => {
        expect(result.current).toEqual([
          ranger.TYPE_RESOURCE_ID,
          label.TYPE_RESOURCE_ID,
        ]);
      });
      await client.access.policies.delete(labels.key);
      await waitFor(() => {
        expect(result.current).toEqual([ranger.TYPE_RESOURCE_ID]);
      });
    });
  });

  describe("useCreatable", () => {
    it("should keep only the resources the user can create", async () => {
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "create"],
      );
      const ids = [ranger.TYPE_RESOURCE_ID, label.TYPE_RESOURCE_ID];
      const { result } = renderHook(() => Access.useCreatable(ids), {
        wrapper: await createAsyncSynnaxWrapper({ client: userClient }),
      });
      await waitFor(() => {
        expect(result.current).toEqual([ranger.TYPE_RESOURCE_ID]);
      });
    });
  });

  describe("useDeleteGranted", () => {
    it("should return true when user has all required permissions", async () => {
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "update", "delete"],
      );
      const { result } = renderHook(
        () => Access.useDeleteGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });

    it("should return false when user lacks delete permission", async () => {
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "update"],
      );
      const { result } = renderHook(
        () => Access.useDeleteGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, false);
    });
  });

  describe("useCreateGranted", () => {
    it("should return true when user has retrieve and create permissions", async () => {
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "create"],
      );
      const { result } = renderHook(
        () => Access.useCreateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, true);
    });

    it("should return false when user lacks create permission", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const { result } = renderHook(
        () => Access.useCreateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      await waitForValue(result, false);
    });
  });

  describe("viewGranted", () => {
    it("should return true when the user has retrieve permission", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve"],
        policyName,
      );
      const wrapper = await createAsyncSynnaxWrapper({ client: userClient });
      const { result: grantedResult } = await renderHookSuspended(
        () => Access.useRetrieveGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper },
      );
      await waitForValue(grantedResult, true);
      const result = Access.viewGranted({
        client: userClient,
        id: ranger.TYPE_RESOURCE_ID,
      });
      expect(result).toBe(true);
    });
  });

  describe("updateGranted", () => {
    it("should return true when the user has retrieve and update permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "update", "create"],
        policyName,
      );
      const wrapper = await createAsyncSynnaxWrapper({ client: userClient });
      const { result: grantedResult } = renderHook(
        () => Access.useUpdateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper },
      );
      await waitForValue(grantedResult, true);
      const result = Access.updateGranted({
        client: userClient,
        id: ranger.TYPE_RESOURCE_ID,
      });
      expect(result).toBe(true);
    });
  });

  describe("deleteGranted", () => {
    it("should return true when the user has all required permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "update", "delete"],
        policyName,
      );
      const wrapper = await createAsyncSynnaxWrapper({ client: userClient });
      const { result: grantedResult } = renderHook(
        () => Access.useDeleteGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper },
      );
      await waitForValue(grantedResult, true);
      const result = Access.deleteGranted({
        client: userClient,
        id: ranger.TYPE_RESOURCE_ID,
      });
      expect(result).toBe(true);
    });
  });

  describe("createGranted", () => {
    it("should return true when the user has retrieve and create permissions", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "create"],
        policyName,
      );
      const wrapper = await createAsyncSynnaxWrapper({ client: userClient });
      const { result: grantedResult } = renderHook(
        () => Access.useCreateGranted(ranger.TYPE_RESOURCE_ID),
        { wrapper },
      );
      await waitForValue(grantedResult, true);
      const result = Access.createGranted({
        client: userClient,
        id: ranger.TYPE_RESOURCE_ID,
      });
      expect(result).toBe(true);
    });
  });

  describe("useEnsurePermissions", () => {
    it("should grant a read on its first committed render", async () => {
      const userClient = await createUserClient([ranger.TYPE_RESOURCE_ID]);
      const { result } = await renderHookSuspended(
        () => {
          Access.useEnsurePermissions({});
          return Access.useRetrieveGranted(ranger.TYPE_RESOURCE_ID);
        },
        { wrapper: await createAsyncSynnaxWrapper({ client: userClient }) },
      );
      expect(result.current).toBe(true);
    });

    it("should cache every policy the current user holds", async () => {
      const policyName = id.create();
      const userClient = await createUserClient(
        [ranger.TYPE_RESOURCE_ID],
        ["retrieve", "create"],
        policyName,
      );
      await renderHookSuspended(() => Access.useEnsurePermissions({}), {
        wrapper: await createAsyncSynnaxWrapper({ client: userClient }),
      });
      const policies = cachedPoliciesOf(userClient).filter(
        (p) => p.name === policyName,
      );
      expect(policies.length).toBe(1);
      expect(policies[0].actions).toContain("retrieve");
      expect(policies[0].actions).toContain("create");
    });
  });
});
