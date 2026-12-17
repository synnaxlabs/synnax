// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type sift, status, type Synnax, TimeSpan } from "@synnaxlabs/client";
import * as z from "zod";

import { Environment } from "@/feature/sift/environment";

const LIST_TIMEOUT = TimeSpan.seconds(15);

const listResultZ = z.object({
  /** The names of the assets the environment can see, in the order Sift lists them. */
  assets: z.string().array(),
  /** The asset of the newest upload to the environment, or empty. */
  last: z.string(),
});

export interface ListResult extends z.infer<typeof listResultZ> {}

/**
 * Lists the Sift assets that an environment can see, through the scan task on its
 * rack.
 *
 * @throws {Error} if the scan task fails the command, such as when Sift is unreachable.
 */
export const list = async (
  client: Synnax,
  key: sift.environment.Key,
): Promise<ListResult> => {
  const env = await client.sift.environments.retrieve({ key });
  const scanTask = await client.tasks.retrieve({
    type: Environment.SCAN_TYPE,
    rack: env.rack,
    one: true,
    schemas: Environment.SCAN_SCHEMAS,
  });
  const res = await scanTask.executeCommandSync({
    type: Environment.LIST_ASSETS_COMMAND_TYPE,
    timeout: LIST_TIMEOUT,
    args: { environment: key },
  });
  if (res.variant === "error") throw status.toError(res);
  return listResultZ.parse(res.details?.data);
};
