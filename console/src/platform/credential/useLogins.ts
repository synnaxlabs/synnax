// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth, user } from "@synnaxlabs/client";
import { Credential, type Flux, Synnax } from "@synnaxlabs/pluto";
import { useEffect } from "react";

import { Core } from "@/platform/core";
import { OIDC } from "@/platform/credential/oidc";

/** How a user can log in to the connected Core. */
export interface Login {
  username?: string;
  /** What the Core accepts from the user, by name, such as "Password" or "Google". */
  methods: string[];
  /** Whether the user holds an invite that can still give them a login. */
  invited: boolean;
}

export interface UseLoginsReturn {
  /** Gives the login of a user, or undefined while it is not known. */
  loginOf: (key: user.Key) => Login | undefined;
  /** Why the logins could not be read. */
  failure?: Flux.ErrorResult["status"];
}

/**
 * Reads how each user can log in, and leaves out what the Core does not accept, such as
 * an account of a provider it no longer offers.
 */
export const useLogins = (): UseLoginsReturn => {
  const client = Synnax.use();
  const accepted = Core.useAcceptedMethods(client?.params);
  const { providers, pending } = Core.useProviders(client?.params, true);
  const invalidate = Credential.Logins.useInvalidate();
  // Drop an older answer, so each mount reads again. Effects run in order, so this one
  // stays above the read that fetches.
  useEffect(() => invalidate({}), []);
  const result = Credential.Logins.useResult({});
  const nameOf = ({ issuer }: auth.oidc.Link): string | undefined => {
    // When the read of the providers fails, no account can be ruled out.
    if (providers == null) return "Provider";
    const provider = providers.find((p) => p.issuer === issuer);
    return provider == null ? undefined : OIDC.display(provider).label;
  };
  const loginOf = (key: user.Key): Login | undefined => {
    const logins = result.data?.[key];
    if (logins == null || accepted.pending || pending) return undefined;
    const { username, links, apiKey, invited } = logins;
    const methods = [...new Set(links.map(nameOf).filter((name) => name != null))];
    if (accepted.password && username != null) methods.unshift("Password");
    if (accepted.apiKey && apiKey) methods.push("API key");
    return { username, methods, invited };
  };
  return { loginOf, failure: result.variant === "error" ? result.status : undefined };
};
