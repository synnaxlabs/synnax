// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, Synnax, user } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  pointAtOIDC,
  serveOIDC,
  type ServeOIDCParams,
} from "@/platform/core/server/testutil";
import { Credential } from "@/platform/credential";
import { createConsoleWrapper, disableActEnvironment } from "@/testutil";

// the local auth server answers outside any act
disableActEnvironment();

const GOOGLE: auth.OIDCLogin = {
  provider: "google",
  issuer: "https://accounts.google.com",
  authorizationEndpoint: "https://accounts.google.com/o/oauth2/v2/auth",
  clientId: "synnax",
};

const createUser = async (client: Synnax): Promise<user.User> => {
  const [role] = await client.access.roles.retrieve({ limit: 1 });
  return await client.users.create({ name: uniqueName("user"), role: role.key });
};

const createLink = (key: user.Key, issuer: string): auth.oidc.Link => ({
  key: crypto.randomUUID(),
  user: key,
  issuer,
  account: "1234567890",
  label: "ada@example.com",
});

const renderLogins = async (client: Synnax, params: ServeOIDCParams) => {
  pointAtOIDC(client, await serveOIDC(params));
  const { wrapper } = await createConsoleWrapper({ client });
  return renderHook(() => Credential.useLogins(), { wrapper }).result;
};

describe("useLogins", () => {
  it("should name the provider of a linked account", async () => {
    const client = createTestClient();
    const { key } = await createUser(client);
    const result = await renderLogins(client, {
      providers: [GOOGLE],
      links: [createLink(key, GOOGLE.issuer)],
    });
    await waitFor(() =>
      expect(result.current.loginOf(key)?.methods).toEqual(["Google"]),
    );
  });

  it("should leave out an account of a provider that the Core dropped", async () => {
    const client = createTestClient();
    const { key } = await createUser(client);
    const result = await renderLogins(client, {
      providers: [GOOGLE],
      links: [createLink(key, "https://old.example.com")],
    });
    await waitFor(() => expect(result.current.loginOf(key)?.methods).toEqual([]));
  });

  it("should name a provider once for two accounts", async () => {
    const client = createTestClient();
    const { key } = await createUser(client);
    const other = { ...GOOGLE, issuer: "https://google.example.com" };
    const result = await renderLogins(client, {
      providers: [GOOGLE, other],
      links: [createLink(key, GOOGLE.issuer), createLink(key, other.issuer)],
    });
    await waitFor(() =>
      expect(result.current.loginOf(key)?.methods).toEqual(["Google"]),
    );
  });

  it("should count every account when the providers cannot be read", async () => {
    const client = createTestClient();
    const { key } = await createUser(client);
    const result = await renderLogins(client, {
      methodsFailed: true,
      links: [createLink(key, GOOGLE.issuer)],
    });
    await waitFor(() =>
      expect(result.current.loginOf(key)?.methods).toEqual(["Provider"]),
    );
  });
});
