// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { access } from "@synnaxlabs/client";
import { createEmptyRole, createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { Role } from "@/access/role";
import { Flux } from "@/flux";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("queries", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("list", () => {
    it("should list the matching roles in name order", async () => {
      const prefix = id.create();
      const b = await client.access.roles.create({ name: `${prefix}-b` });
      const a = await client.access.roles.create({ name: `${prefix}-a` });
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.access.roles, {
            name: "roles",
            query: {
              where: { name: { in: [a.name, b.name] } },
              order: { field: "name" },
            },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
        expect(result.current.data).toEqual([a.key, b.key]);
      });
      expect(result.current.getItem(a.key)?.name).toEqual(a.name);
    });
  });

  describe("use", () => {
    it("should retrieve a single role by key", async () => {
      const testRole = await client.access.roles.create({
        name: "singleRole",
        description: "Single role description",
      });

      const { result } = await renderHookSuspended(
        () => Role.use({ key: testRole.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());

      expect(result.current?.key).toEqual(testRole.key);
      expect(result.current?.name).toEqual("singleRole");
      expect(result.current?.description).toEqual("Single role description");
    });

    it("should handle retrieve with valid role key", async () => {
      const role = await client.access.roles.create({
        name: "validRole",
        description: "Valid description",
      });

      const { result } = await renderHookSuspended(() => Role.use({ key: role.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current).not.toBeNull());

      expect(result.current).not.toBeNull();
      expect(result.current?.key).toEqual(role.key);
      expect(result.current?.description).toEqual("Valid description");
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the roles with the keys", async () => {
      const prefix = id.create();
      const a = await client.access.roles.create({ name: `${prefix}-a` });
      const b = await client.access.roles.create({ name: `${prefix}-b` });
      const { result } = await renderHookSuspended(
        () => Role.useMultiple({ keys: [a.key, b.key] }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current?.map(({ key }) => key).sort()).toEqual(
          [a.key, b.key].sort(),
        ),
      );
    });
  });

  describe("useResultForUser", () => {
    const createUser = async (role: access.role.Key) =>
      await client.users.create({ name: "Test User", role });

    it("should return the role the user holds", async () => {
      const role = await createEmptyRole(client);
      const u = await createUser(role.key);

      const { result } = renderHook(() => Role.useResultForUser({ user: u.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.key).toEqual(role.key));
      expect(result.current.data?.name).toEqual(role.name);
    });

    it("should pick up a role given by another client", async () => {
      const remote = createTestClient();
      const [from, to] = await Promise.all([
        createEmptyRole(client),
        createEmptyRole(client),
      ]);
      const u = await createUser(from.key);

      const { result } = renderHook(() => Role.useResultForUser({ user: u.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.key).toEqual(from.key));
      await remote.users.setRole(u.key, to.key);
      await waitFor(() => expect(result.current.data?.key).toEqual(to.key));
    });

    it("should not read at all when the query is null", async () => {
      const { result } = renderHook(() => Role.useResultForUser(null), { wrapper });
      expect(result.current.data).toBeUndefined();
    });
  });
});
