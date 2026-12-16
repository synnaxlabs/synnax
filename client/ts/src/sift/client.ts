// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeRange,
  type CrudeTimeSpan,
  TimeRange,
  TimeSpan,
} from "@synnaxlabs/x";
import * as z from "zod";

import type { channel } from "@/channel";
import type { ranger } from "@/ranger";
import { siftEnvironment } from "@/sift/environment";
import type { status } from "@/status";
import type { task } from "@/task";

export const SCAN_TYPE = "sift_scan";
export const UPLOAD_COMMAND_TYPE = "upload";

const scanSchemas = {
  type: z.literal(SCAN_TYPE),
  config: z.record(z.string(), z.unknown()),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

const uploadDataZ = z.object({ status: z.string() });

/** The scan task of the environment's rack refused the upload. */
export class UploadRejectedError extends Error {
  /** The reply of the scan task. */
  readonly status: status.Status;

  constructor(reply: status.Status) {
    super(
      reply.description === ""
        ? reply.message
        : `${reply.message}: ${reply.description}`,
    );
    this.name = "UploadRejectedError";
    this.status = reply;
  }
}

export interface UploadParams {
  /** The name of the Sift asset that receives the data. */
  asset: string;
  /** The channels to upload. */
  channels: channel.Key[];
  /** The key of the range to upload. Its labels become the tags of a Sift run. */
  rangeKey?: ranger.Key;
  /** A time span to upload in place of a range. It makes no run. */
  timeRange?: CrudeTimeRange;
  /** How long to wait for the Core to queue the upload. Defaults to 15 seconds. */
  timeout?: CrudeTimeSpan;
}

export interface ClientConfig extends siftEnvironment.ClientConfig {
  tasks: task.Client;
}

/** Client groups the clients of the Sift resources. */
export class Client {
  readonly environments: siftEnvironment.Client;
  private readonly tasks: task.Client;

  constructor(cfg: ClientConfig) {
    this.environments = new siftEnvironment.Client(cfg);
    this.tasks = cfg.tasks;
  }

  /**
   * Queues an upload of stored data to a Sift asset. The upload runs in the Core, which
   * reports its progress in a status. Deleting the status cancels the upload.
   * @param env - The Sift environment to upload to.
   * @returns the key of the status of the upload.
   * @throws {UploadRejectedError} if the Core does not queue the upload, such as when
   * neither or both of rangeKey and timeRange are set.
   * @throws {NotFoundError} if the rack of the environment has no Sift scan task.
   * @throws once the timeout passes.
   */
  async upload(
    env: siftEnvironment.Environment,
    {
      asset,
      channels,
      rangeKey,
      timeRange,
      timeout = TimeSpan.seconds(15),
    }: UploadParams,
  ): Promise<status.Key> {
    const args: Record<string, unknown> = { environment: env.key, asset, channels };
    if (rangeKey != null) args.range = rangeKey;
    if (timeRange != null) {
      // Case conversion drops the JSON form of a TimeRange, so the span goes as bare
      // values.
      const { start, end } = new TimeRange(timeRange);
      args.timeRange = { start: start.valueOf(), end: end.valueOf() };
    }
    const scan = await this.tasks.retrieve({
      type: SCAN_TYPE,
      rack: env.rack,
      one: true,
      schemas: scanSchemas,
    });
    const reply = await scan.executeCommandSync({
      type: UPLOAD_COMMAND_TYPE,
      args,
      timeout,
    });
    if (reply.variant === "error") throw new UploadRejectedError(reply);
    const data = uploadDataZ.safeParse(reply.details.data);
    if (!data.success)
      throw new Error("The Core queued the upload without naming its status");
    return data.data.status;
  }
}
