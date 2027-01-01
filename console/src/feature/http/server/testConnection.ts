// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type http, type secret, type Synnax, TimeSpan } from "@synnaxlabs/client";

import { SCAN_TYPE } from "@/feature/http/device/scan";
import type { FormValues } from "@/feature/http/server/queries";
import { Device } from "@/platform/device";
import type { Secret } from "@/platform/secret";

const authSecret = (auth: http.auth.Auth): secret.Key | undefined => {
  switch (auth.type) {
    case "bearer":
      return auth.token;
    case "basic":
    case "digest":
      return auth.password;
    case "api_key_header":
    case "api_key_query_param":
      return auth.key;
    default:
      return undefined;
  }
};

/**
 * @returns the secrets and certificates that the Driver reads to connect to server:
 * the secret of its login, and the client certificate of its TLS transport.
 */
const grantSources = ({ auth, transport }: FormValues): Secret.GrantSources => ({
  secrets: [authSecret(auth)],
  certificates: [transport.type === "tls" ? transport.clientCertificate : undefined],
});

// The Driver waits at most this long for the health check, as its scan task runs one
// command at a time.
const MAX_TIMEOUT = TimeSpan.seconds(10);
// The reply also waits for the answer of the Core.
const MARGIN = TimeSpan.seconds(15);

/**
 * Sends the health check of a server once, through the scan task of its rack. The
 * server need not be saved.
 * @throws the reason that the health check fails.
 */
export const testConnection = async (
  client: Synnax,
  values: FormValues,
): Promise<void> => {
  const { key: _, status: __, ...server } = values;
  const requested = new TimeSpan(server.timeout);
  const wait = requested.greaterThan(MAX_TIMEOUT) ? MAX_TIMEOUT : requested;
  await Device.testConnection(
    client,
    { type: SCAN_TYPE, rack: server.rack },
    { timeout: wait.add(MARGIN), args: { server }, sources: grantSources(values) },
  );
};
