// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { batch, Synnax as Client } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";

import { Errors } from "@/platform/errors";

const FAILED = "Failed to move to project";

export interface Move {
  (createRequests: (client: Client) => batch.Request[], onMoved?: () => void): void;
}

/**
 * Returns a function that moves records to another project in one request. When the
 * Core refuses the move, every record stays, and a status says why.
 */
export const useMove = (): Move => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (createRequests, onMoved) =>
    handleError(async () => {
      if (client == null) return;
      try {
        await client.batch.send(createRequests(client));
      } catch (e) {
        const description = Errors.nameRefusal(e);
        if (description == null) throw errors.fromUnknown(e);
        addStatus({ variant: "error", message: FAILED, description });
        return;
      }
      onMoved?.();
    }, FAILED);
};
