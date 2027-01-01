// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  type ranger,
  type sift,
  type status,
  UploadRejectedError,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { type CrudeTimeRange, errors } from "@synnaxlabs/x";
import { useState } from "react";

export type Rejection = Pick<status.Status, "message" | "description">;

export interface QueueUploadParams extends Pick<
  sift.UploadDetails,
  "device" | "asset" | "channels"
> {
  /** The name the statuses show. */
  name: string;
  /** The key of the range to upload, or a plain time range. */
  source: ranger.Key | CrudeTimeRange;
  /** Runs once the Core queues the upload. */
  onQueued?: () => void;
  /** Runs when the Core rejects the upload, in place of the status that reports it. */
  onRejection?: (rejection: Rejection) => void;
}

export interface UseQueueUploadReturn {
  /** Queues an upload to Sift. Reports the result, and each failure, as a status. */
  queue: (params: QueueUploadParams) => Promise<void>;
  /** Whether the Core has yet to answer the last call to queue. */
  pending: boolean;
}

export const useQueueUpload = (): UseQueueUploadReturn => {
  const client = Synnax.use();
  const handleError = Status.useAsyncErrorHandler();
  const addStatus = Status.useAdder();
  const [pending, setPending] = useState(false);
  const queue = async ({
    name,
    source,
    device,
    asset,
    channels,
    onQueued,
    onRejection,
  }: QueueUploadParams): Promise<void> => {
    setPending(true);
    await handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        const from =
          typeof source === "string" ? { rangeKey: source } : { timeRange: source };
        const env = await client.sift.environments.retrieve({ key: device });
        try {
          await client.sift.upload(env, { asset, channels, ...from });
        } catch (e) {
          if (!(e instanceof UploadRejectedError)) throw errors.fromUnknown(e);
          const rejection = e.toStatus();
          if (onRejection != null) onRejection(rejection);
          else addStatus({ variant: "error", name, ...rejection });
          return;
        }
        addStatus({ variant: "success", name, message: "Queued upload to Sift" });
        onQueued?.();
      },
      { message: "Failed to upload to Sift", name },
    );
    setPending(false);
  };
  return { queue, pending };
};
