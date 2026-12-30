// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type opcua, TimeSpan } from "@synnaxlabs/client";

import type { Secret } from "@/platform/secret";

/**
 * @returns the secrets and certificates that the Driver reads to connect: the password,
 * the login certificate, and the client certificate of a secured connection.
 */
export const grantSources = ({
  auth,
  security,
}: opcua.server.Connection): Secret.GrantSources => ({
  secrets: [auth.type === "username" ? auth.password : undefined],
  certificates: [
    auth.type === "certificate" ? auth.certificate : undefined,
    security.mode !== "none" ? security.clientCertificate : undefined,
  ],
});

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
