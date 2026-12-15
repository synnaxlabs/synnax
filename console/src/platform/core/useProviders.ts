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
import { Status } from "@synnaxlabs/lyra/status";
import { errors } from "@synnaxlabs/x";
import { useState } from "react";

import { Session } from "@/session";

/** The address of a Core, which may name the CNSA 2.0 proxy or ask for it. */
type Target = auth.TokenlessParams & { cnsa2?: boolean };

/**
 * Reads where to log in through each provider of a Core, without a session.
 * @param core - The address of the Core.
 * @param enabled - Whether to read them. A false value reports no providers.
 * @returns The providers, undefined while they load, or null after their read fails.
 * A failed read reports an error status.
 */
export const useProviders = (
  core: Target | undefined,
  enabled: boolean,
): auth.OIDCLogin[] | null | undefined => {
  const host = core?.host;
  const port = core?.port;
  const insecure = core?.insecure;
  const tlsProxy = core?.tlsProxy ?? Session.Core.tlsProxyOf(core?.cnsa2);
  const key =
    !enabled || host == null || port == null
      ? null
      : `${host}:${port}:${insecure}:${tlsProxy}`;
  const [found, setFound] = useState<{
    key: string;
    providers: auth.OIDCLogin[] | null;
  }>();
  const handleError = Status.useErrorHandler();
  useAsyncEffect(
    async (signal) => {
      if (key == null || host == null || port == null) return;
      const tokenless = auth.createTokenlessClient({ host, port, insecure, tlsProxy });
      handleError(async () => {
        let providers: auth.OIDCLogin[];
        try {
          providers = await auth.retrieveProviders(tokenless);
        } catch (e) {
          if (!signal.aborted) setFound({ key, providers: null });
          throw errors.fromUnknown(e);
        }
        if (!signal.aborted) setFound({ key, providers });
      }, "Failed to retrieve the login providers");
    },
    [key],
  );
  if (key == null) return [];
  return found?.key === key ? found.providers : undefined;
};
