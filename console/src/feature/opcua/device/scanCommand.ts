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
  rack as clientRack,
  type secret,
  status,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { type record, TimeSpan } from "@synnaxlabs/x";
import type { z } from "zod";

import { type SCAN_SCHEMAS, SCAN_TYPE } from "@/feature/opcua/device/scan";
import { retrieveGrantItems } from "@/feature/opcua/server/command";

interface SendScanCommandParams {
  type: string;
  args: record.Unknown;
  timeout?: TimeSpan;
  /**
   * The secrets that the command reads. When set, the rack reads them only through a
   * grant for this one command, so the command carries the grant in place of args.
   */
  secrets?: secret.Key[];
  /** The file certificates that the command reads, through the grant as secrets are. */
  certificates?: certificate.Key[];
}

/**
 * Runs a command on the OPC UA scan task of a rack and waits for its reply.
 * @returns The status of the reply, which can be a failure.
 */
export const sendScanCommand = async (
  client: Synnax,
  rack: number,
  {
    type,
    args,
    timeout = TimeSpan.seconds(10),
    secrets = [],
    certificates = [],
  }: SendScanCommandParams,
): Promise<task.Status<(typeof SCAN_SCHEMAS)["statusData"]>> => {
  const scanTask = await client.tasks.retrieve<typeof SCAN_SCHEMAS>({
    type: SCAN_TYPE,
    rack,
    one: true,
  });
  if (secrets.length === 0 && certificates.length === 0)
    return await scanTask.executeCommandSync({ type, timeout, args });
  const grant = await client.secrets.grant({
    subject: clientRack.resourceID(rack),
    secrets,
    certificates,
    command: { task: scanTask.key, type, args },
  });
  return await scanTask.executeCommandSync({ type, timeout, args: { grant } });
};

/** A server that scan commands reach. */
export interface ScanTarget {
  key: string;
  name: string;
  rack: number;
  /** The connection of a typed server, which commands carry in place of its key. */
  connection?: opcua.server.Connection;
  /** How long a command that connects to the server may take. */
  commandTimeout: TimeSpan;
  /** How long a read node command may take. */
  readNodeTimeout: TimeSpan;
}

/**
 * @returns the parameters that name the target in a scan command, with the secrets and
 * certificates that its connection reads.
 */
export const targetParams = async (
  client: Synnax,
  { key, connection }: ScanTarget,
): Promise<
  Required<Pick<SendScanCommandParams, "args" | "secrets" | "certificates">>
> =>
  connection == null
    ? { args: { device: key }, secrets: [], certificates: [] }
    : {
        args: { serverConnection: connection },
        ...(await retrieveGrantItems(client, connection)),
      };

interface ExecuteScanCommandParams<Z extends z.ZodType> extends SendScanCommandParams {
  /** The schema of the data of the reply. */
  schema: Z;
}

/**
 * Runs a command on the OPC UA scan task of a rack and waits for its reply.
 * @returns The data of the reply.
 * @throws {Error} if the command fails, with the status of the failure, or if the data
 * of the reply does not match the schema.
 */
export const executeScanCommand = async <Z extends z.ZodType>(
  client: Synnax,
  rack: number,
  { schema, ...params }: ExecuteScanCommandParams<Z>,
): Promise<z.infer<Z>> => {
  const res = await sendScanCommand(client, rack, params);
  if (res.variant === "error") throw status.toError(res);
  return schema.parse(res.details?.data);
};
