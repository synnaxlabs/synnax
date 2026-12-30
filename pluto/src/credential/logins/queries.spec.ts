// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, user } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Credential } from "@/credential";
import { createAsyncSynnaxWrapper } from "@/testutil";

describe("Logins queries", () => {
  const createUser = async (client: Synnax): Promise<user.User> => {
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    return await client.users.create({ name: uniqueName("user"), role: role.key });
  };

  it("should report the password, API key, and invite of each user", async () => {
    const client = createTestClient();
    const none = await createUser(client);
    const withPassword = await createUser(client);
    const withKey = await createUser(client);
    const invited = await createUser(client);
    const username = uniqueName("ada");
    await client.auth.passwords.create({
      subject: user.resourceID(withPassword.key),
      username,
      password: "synnax-password",
    });
    await client.auth.apiKeys.create({
      subject: user.resourceID(withKey.key),
      name: "script",
    });
    await client.auth.oidc.invites.create(invited.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Credential.Logins.useResult({}), { wrapper });
    await waitFor(() => expect(result.current.data).toBeDefined());
    const empty = { links: [], apiKey: false, invited: false };
    expect(result.current.data?.[none.key]).toEqual(empty);
    expect(result.current.data?.[withPassword.key]).toEqual({ ...empty, username });
    expect(result.current.data?.[withKey.key]).toEqual({ ...empty, apiKey: true });
    expect(result.current.data?.[invited.key]).toEqual({ ...empty, invited: true });
  });

  it("should read a new password after a refresh", async () => {
    const client = createTestClient();
    const { key } = await createUser(client);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => ({
        logins: Credential.Logins.useResult({}),
        refresh: Credential.Logins.useRefresh(),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.logins.data?.[key]).toBeDefined());
    const username = uniqueName("ada");
    await client.auth.passwords.create({
      subject: user.resourceID(key),
      username,
      password: "synnax-password",
    });
    act(() => result.current.refresh({}));
    await waitFor(() =>
      expect(result.current.logins.data?.[key].username).toEqual(username),
    );
  });
});
