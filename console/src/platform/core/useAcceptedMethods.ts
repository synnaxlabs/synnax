// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { useState } from "react";

import { Session } from "@/session";

/** The address of a Core, which may name its TLS proxy or say which one it needs. */
type Target = auth.TokenlessParams & Session.Core.Trust;

export interface AcceptedMethods {
  /** Whether the first read still runs, so the methods are the default ones. */
  pending: boolean;
  /** Whether the Core accepts a username and password. */
  password: boolean;
  /** Whether the Core accepts an OpenID Connect provider. */
  oidc: boolean;
  /** Whether the Core accepts an API key. */
  apiKey: boolean;
}

const DEFAULT_ACCEPTED: Read["methods"] = {
  password: true,
  oidc: false,
  apiKey: true,
};

interface Read {
  address: string;
  methods: Omit<AcceptedMethods, "pending">;
}

/**
 * Reads the login methods a Core accepts, without a session.
 * @param core - The address of the Core. Undefined reports the default methods.
 * @returns The accepted methods. An unreachable Core, or one older than the methods
 * endpoint, reports the default methods: a connection status reports the first, and
 * the second accepts passwords.
 */
export const useAcceptedMethods = (core?: Target): AcceptedMethods => {
  const host = core?.host;
  const port = core?.port;
  const insecure = core?.insecure;
  const tlsProxy = core?.tlsProxy ?? Session.Core.tlsProxyOf(core);
  const address = `${host}:${port}:${insecure}:${tlsProxy}`;
  const [read, setRead] = useState<Read | null>(null);
  useAsyncEffect(
    async (signal) => {
      if (host == null || port == null) return;
      const tokenless = auth.createTokenlessClient({ host, port, insecure, tlsProxy });
      const methods = await auth.retrieveMethods(tokenless).catch(() => null);
      if (signal.aborted) return;
      setRead({
        address,
        methods:
          methods == null
            ? DEFAULT_ACCEPTED
            : {
                password: methods.includes("password"),
                oidc: methods.includes("oidc"),
                apiKey: methods.includes("api_key"),
              },
      });
    },
    [host, port, insecure, tlsProxy],
  );
  if (read?.address !== address) return { ...DEFAULT_ACCEPTED, pending: true };
  return { ...read.methods, pending: false };
};
