// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, user } from "@synnaxlabs/client";
import { Credential, Synnax } from "@synnaxlabs/pluto";
import { useEffect } from "react";

import { Core } from "@/platform/core";
import { display } from "@/platform/credential/oidc/brand";

/** How a user can log in to the connected Core. */
export interface Login {
  username?: string;
  /** What the Core accepts from the user, by name, such as "Password" or "Google". */
  methods: string[];
  /** Whether the user holds an invite that can still give them a login. */
  invited: boolean;
}

/**
 * Reads how each user can log in, and leaves out what the Core does not accept, such as
 * an account of a provider it no longer offers.
 * @returns a function that gives the login of a user, or undefined until it is known.
 */
export const useLogins = (): ((key: user.Key) => Login | undefined) => {
  const client = Synnax.use();
  const accepted = Core.useAcceptedMethods(client?.params);
  const { providers, pending } = Core.useProviders(client?.params, true);
  const { data } = Credential.Logins.useResult({});
  const invalidate = Credential.Logins.useInvalidate();
  // Drop the answer on unmount so the next mount shows changes made elsewhere.
  useEffect(() => () => invalidate({}), []);
  const nameOf = ({ issuer }: auth.oidc.Link): string | undefined => {
    // When the read of the providers fails, no account can be ruled out.
    if (providers == null) return "Provider";
    const provider = providers.find((p) => p.issuer === issuer);
    return provider == null ? undefined : display(provider).label;
  };
  return (key) => {
    const logins = data?.[key];
    if (logins == null || pending) return undefined;
    const { username, links, apiKey, invited } = logins;
    const methods = links.map(nameOf).filter((name) => name != null);
    if (accepted.password && username != null) methods.unshift("Password");
    if (accepted.apiKey && apiKey) methods.push("API key");
    return { username, methods, invited };
  };
};
