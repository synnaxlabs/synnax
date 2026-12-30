// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import type { installation } from "@/installation";

const updateStateZ = z.object({
  state: z.object({
    version: z.string(),
    phase: z.string(),
    diskFull: z.boolean().default(false),
    activities: z
      .object({
        type: z.string(),
        name: z.string(),
        started: TimeStamp.z,
        autoStart: z.boolean().optional(),
      })
      .array()
      .default(() => []),
  }),
  update: z
    .object({
      from: z.string(),
      to: z.string().optional(),
      phase: z.string(),
      step: z.string(),
      undo: z.boolean(),
      started: TimeStamp.z,
      error: z.string().optional(),
    })
    .optional(),
  updateBlocks: z
    .string()
    .array()
    .default(() => []),
  refusedVersion: z.string().optional(),
});
const retrieveUpdateResZ = z.object({ installation: updateStateZ.nullable() });

/**
 * The part of the info of a Core that an update of linked Cores needs. A newer release
 * can add a value to a phase, a step, or a block, so each of them is any text.
 */
export interface UpdateState extends z.infer<typeof updateStateZ> {}

/**
 * Reads how the update of a Core goes, also from a Core that has a newer release than
 * this client. The retrieve method of the client refuses a value that it does not know.
 * @returns null when the Core does not run as a service.
 * @throws {AccessDeniedError} if the caller is no administrator of the Core.
 */
export const retrieveUpdate = async (
  client: installation.Client,
): Promise<UpdateState | null> => {
  const { installation } = await client.unary.send(
    "/installation/retrieve",
    undefined,
    z.void(),
    retrieveUpdateResZ,
  );
  return installation;
};
