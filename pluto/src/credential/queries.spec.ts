// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { user } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestUser,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Credential } from "@/credential";
import { createAsyncSynnaxWrapper } from "@/testutil";

describe("Credential queries", () => {
  it("should reset every credential of a user", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: u } = await createTestUser(client, {
      role,
      username: uniqueName("reset"),
      password: "the-old-password",
    });
    const subject = user.resourceID(u.key);
    await client.auth.apiKeys.create({ subject, name: "script" });
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Credential.useReset(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ user: u.key, password: "the-new-password" });
    });
    expect(result.current.variant).toBe("success");
    expect(await client.auth.apiKeys.retrieve([subject])).toEqual([]);
  });
});
