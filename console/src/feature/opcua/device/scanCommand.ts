// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, type Synnax } from "@synnaxlabs/client";
import type { record, TimeSpan } from "@synnaxlabs/x";
import type { z } from "zod";

import { SCAN_TYPE } from "@/feature/opcua/device/scan";
import { Device } from "@/platform/device";

/** A server that scan commands reach. */
export interface ScanTarget {
  key: string;
  name: string;
  rack: number;
  /** How long a read node command may take. */
  readNodeTimeout: TimeSpan;
}

/**
 * @returns the arguments that name the target in a scan command. The rack reads the
 * connection of the stored server, with its secrets and certificates.
 */
export const targetArgs = ({ key }: ScanTarget): record.Unknown => ({ device: key });

interface ExecuteScanCommandParams<Z extends z.ZodType> extends Device.ScanCommand {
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
  const res = await Device.sendScanCommand(client, { type: SCAN_TYPE, rack }, params);
  if (res.variant === "error") throw status.toError(res);
  return schema.parse(res.details?.data);
};
