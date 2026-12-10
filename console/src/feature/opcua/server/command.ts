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
  type opcua,
  type secret,
  type Synnax,
  TimeSpan,
} from "@synnaxlabs/client";

export interface GrantItems {
  secrets: secret.Key[];
  certificates: certificate.Key[];
}

const addCertificate = async (
  client: Synnax,
  key: certificate.Key,
  items: GrantItems,
): Promise<void> => {
  const c = await client.certificates.retrieve(key);
  if (c.source === "file") items.certificates.push(c.key);
  else if (c.privateKey == null)
    throw new Error(`Certificate ${c.name} has no private key.`);
  else items.secrets.push(c.privateKey);
};

/**
 * @returns the secrets and certificates that the Driver reads to connect: the password,
 * the login certificate, and the client certificate of a secured connection.
 */
export const retrieveGrantItems = async (
  client: Synnax,
  { auth, security }: opcua.server.Connection,
): Promise<GrantItems> => {
  const items: GrantItems = { secrets: [], certificates: [] };
  if (auth.type === "username" && auth.password != null)
    items.secrets.push(auth.password);
  if (auth.type === "certificate")
    await addCertificate(client, auth.certificate, items);
  if (security.mode !== "none" && security.clientCertificate != null)
    await addCertificate(client, security.clientCertificate, items);
  return items;
};

const MARGIN = TimeSpan.seconds(2);

/**
 * @returns how long to wait for a scan command that connects to the server, which can
 * wait the client timeout once to connect and once more for its request.
 */
export const commandTimeout = ({ clientTimeout }: opcua.server.Connection): TimeSpan =>
  new TimeSpan(clientTimeout).mult(2).add(MARGIN);

/** The time that the Driver reads the details of one node for when unset. */
const DEFAULT_READ_NODE_TIMEOUT = TimeSpan.seconds(20);

/**
 * @returns how long to wait for a read node command, which the Driver stops after the
 * read node timeout of the connection.
 */
export const readNodeTimeout = (connection: opcua.server.Connection): TimeSpan =>
  commandTimeout(connection).add(
    connection.readNodeTimeout == null
      ? DEFAULT_READ_NODE_TIMEOUT
      : new TimeSpan(connection.readNodeTimeout),
  );
