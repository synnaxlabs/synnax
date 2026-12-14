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
import { errors } from "@synnaxlabs/x";
import { useState } from "react";

import { Session } from "@/session";

/** The address of a Core, which may name the CNSA 2.0 proxy or ask for it. */
type Target = auth.TokenlessParams & { cnsa2?: boolean };

/** The state of a read of the login providers of a Core. */
export interface Providers {
  /** The providers, undefined while they load or after their read fails. */
  providers?: auth.OIDCLogin[];
  /** Why the last read failed. A retry keeps it until its own read ends. */
  error?: Error;
  /** Whether a read is still running. */
  pending: boolean;
  /** Reads the providers again. */
  retry: () => void;
}

/**
 * Reads where to log in through each provider of a Core, without a session.
 * @param core - The address of the Core.
 * @param enabled - Whether to read them. A false value reports no providers.
 * @returns The providers, or the error of a failed read. The caller reports the error.
 */
export const useProviders = (core: Target | undefined, enabled: boolean): Providers => {
  const host = core?.host;
  const port = core?.port;
  const insecure = core?.insecure;
  const tlsProxy = core?.tlsProxy ?? Session.Core.tlsProxyOf(core?.cnsa2);
  const [attempt, setAttempt] = useState(0);
  const key =
    !enabled || host == null || port == null
      ? null
      : `${host}:${port}:${insecure}:${tlsProxy}`;
  const [found, setFound] = useState<{
    key: string;
    attempt: number;
    providers?: auth.OIDCLogin[];
    error?: Error;
  }>();
  useAsyncEffect(
    async (signal) => {
      if (key == null || host == null || port == null) return;
      const tokenless = auth.createTokenlessClient({ host, port, insecure, tlsProxy });
      try {
        const providers = await auth.retrieveProviders(tokenless);
        if (!signal.aborted) setFound({ key, attempt, providers });
      } catch (e) {
        if (!signal.aborted) setFound({ key, attempt, error: errors.fromUnknown(e) });
      }
    },
    [key, attempt],
  );
  const retry = (): void => setAttempt((a) => a + 1);
  if (key == null) return { providers: [], pending: false, retry };
  if (found?.key !== key) return { pending: true, retry };
  const { providers, error } = found;
  return { providers, error, pending: found.attempt !== attempt, retry };
};
