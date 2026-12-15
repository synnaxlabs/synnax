// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group } from "@/group";
import { createOf, reduceAll } from "@/sift/environment/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/sift/environment/actions.gen";
import {
  type Environment,
  environmentZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/sift/environment/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/sift/environment/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_sift_environment_set";
export const ACTION_CHANNEL_NAME = "sy_sift_environment_action_set";
export const DELETE_CHANNEL_NAME = "sy_sift_environment_delete";

type Stored = Omit<Environment, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, edits, and deletes Sift environments.
 *
 * create gives each new environment a pending status. It throws a ValidationError if an
 * environment is invalid or its key exists, or if it names a rack that does not run
 * Sift, a client certificate with no private key, or a file certificate or secret of
 * another rack.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "environments"
> {
  /**
   * Builds requests that move environments between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "sift_environment",
      name: "sift.environment",
      table: "Sift environments",
      prose: "Sift environment",
      path: "/sift/environment",
      records: "environments",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: environmentZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...environment }: Environment): Stored => environment,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(group.MEMBER_LINES, d, req.where),
        serverComputed: (req) => serverComputed(group.MEMBER_LINES, req.where),
      },
      createUnkeyed: true,
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }
}
