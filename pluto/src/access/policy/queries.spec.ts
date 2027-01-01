// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { access } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Policy } from "@/access/policy";
import { Flux } from "@/flux";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

// The role that holds every policy these specs create.
let owner: access.role.Role;
beforeAll(async () => {
  owner = await client.access.roles.create({ name: `policy-queries ${id.create()}` });
});

describe("queries", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("list", () => {
    it("should list the policies of a role in name order", async () => {
      const name = `a ${id.create()}`;
      const role = await client.access.roles.create({
        name: `policy-list ${id.create()}`,
      });
      const b = await client.access.policies.create({
        role: role.key,
        name: `b ${id.create()}`,
        objects: [{ type: "channel", key: "1" }],
        actions: ["create"],
      });
      const a = await client.access.policies.create({
        role: role.key,
        name,
        objects: [{ type: "channel", key: "2" }],
        actions: ["delete"],
      });
      const { result } = renderHook(
        () =>
          Flux.useList((c) => c.access.policies, {
            name: "policies",
            query: { where: { roles: [role.key] }, order: { field: "name" } },
          }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => {
        expect(result.current.variant).toEqual("success");
        expect(result.current.data).toEqual([a.key, b.key]);
      });
      expect(result.current.getItem(a.key)?.name).toEqual(name);
    });
  });

  describe("use", () => {
    it("should retrieve a single policy by key", async () => {
      const name = `singlePolicy ${id.create()}`;
      const testPolicy = await client.access.policies.create({
        role: owner.key,
        name,
        objects: [{ type: "channel", key: "single" }],
        actions: ["create", "retrieve", "update"],
      });

      const { result } = await renderHookSuspended(
        () => Policy.use({ key: testPolicy.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());

      expect(result.current?.key).toEqual(testPolicy.key);
      expect(result.current?.name).toEqual(name);
      expect(result.current?.actions).toContain("create");
    });

    it("should handle retrieve with valid policy key", async () => {
      const policy = await client.access.policies.create({
        role: owner.key,
        name: `validPolicy ${id.create()}`,
        objects: [{ type: "user", key: "user1" }],
        actions: ["delete"],
      });

      const { result } = await renderHookSuspended(
        () => Policy.use({ key: policy.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());

      expect(result.current).not.toBeNull();
      expect(result.current?.key).toEqual(policy.key);
    });
  });
});
