// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type certificate,
  type http,
  rack as clientRack,
  type secret,
  type Synnax,
  type task,
  TimeSpan,
} from "@synnaxlabs/client";

import { TEST_CONNECTION_COMMAND_TYPE } from "@/feature/http/device/scan";
import { retrieveScanTask } from "@/feature/http/server/sample";

/** The fields of a server that a connection test sends. */
export type TestedServer = Pick<
  http.server.Server,
  | "rack"
  | "name"
  | "transport"
  | "address"
  | "basePath"
  | "timeout"
  | "maxConcurrentRequests"
  | "auth"
  | "healthCheck"
>;

interface GrantItems {
  secrets: secret.Key[];
  certificates: certificate.Key[];
}

/**
 * @returns the secrets and file certificates that the Driver reads to connect to
 * server: the secret of its login, and the client certificate of its TLS transport.
 */
const retrieveGrantItems = async (
  client: Synnax,
  { auth, transport }: TestedServer,
): Promise<GrantItems> => {
  const items: GrantItems = { secrets: [], certificates: [] };
  if (auth.type === "bearer") items.secrets.push(auth.token);
  else if (auth.type === "basic" && auth.password != null)
    items.secrets.push(auth.password);
  else if (auth.type === "api_key_header" || auth.type === "api_key_query_param")
    items.secrets.push(auth.key);
  if (transport.type !== "tls" || transport.clientCertificate == null) return items;
  const c = await client.certificates.retrieve(transport.clientCertificate);
  if (c.source === "file") items.certificates.push(c.key);
  else if (c.privateKey != null) items.secrets.push(c.privateKey);
  return items;
};

// The Driver waits at most this long for the health check, as its scan task runs one
// command at a time.
const MAX_TIMEOUT = TimeSpan.seconds(10);
// The reply also waits for the answer of the Core.
const MARGIN = TimeSpan.seconds(15);

/**
 * Sends the health check of server once, through the scan task of its rack. The server
 * need not be saved. The rack reads the secrets of the server only through a grant for
 * this one command.
 * @returns the status of the reply, which is an error when the test fails.
 */
export const testConnection = async (
  client: Synnax,
  server: TestedServer,
): Promise<task.Status> => {
  const scanTask = await retrieveScanTask(client, server);
  const requested = new TimeSpan(server.timeout);
  const timeout = (requested.greaterThan(MAX_TIMEOUT) ? MAX_TIMEOUT : requested).add(
    MARGIN,
  );
  const args = { server };
  const { secrets, certificates } = await retrieveGrantItems(client, server);
  if (secrets.length === 0 && certificates.length === 0)
    return await scanTask.executeCommandSync({
      type: TEST_CONNECTION_COMMAND_TYPE,
      timeout,
      args,
    });
  const grant = await client.secrets.grant({
    subject: clientRack.resourceID(server.rack),
    secrets,
    certificates,
    command: { task: scanTask.key, type: TEST_CONNECTION_COMMAND_TYPE, args },
  });
  return await scanTask.executeCommandSync({
    type: TEST_CONNECTION_COMMAND_TYPE,
    timeout,
    args: { grant },
  });
};
