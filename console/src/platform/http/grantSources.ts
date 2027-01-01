// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http, secret, tls } from "@synnaxlabs/client";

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

/** How a server on HTTP or WebSocket checks who connects. */
interface Server {
  auth: http.auth.Auth;
  transport: tls.Transport;
}

/**
 * @returns the secrets and certificates that the Driver reads to connect to server:
 * the secret of its login, and the client certificate of its TLS transport.
 */
export const grantSources = ({ auth, transport }: Server): Secret.GrantSources => ({
  secrets: [authSecret(auth)],
  certificates: [transport.type === "tls" ? transport.clientCertificate : undefined],
});
