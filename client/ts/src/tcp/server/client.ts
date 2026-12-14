// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group } from "@/group";
import { statused } from "@/statused";
import { createOf, reduceAll } from "@/tcp/server/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/tcp/server/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Server,
  serverZ,
  type Status,
  statusZ,
} from "@/tcp/server/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/tcp/server/where.gen";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_tcp_server_set";
export const ACTION_CHANNEL_NAME = "sy_tcp_server_action_set";
export const DELETE_CHANNEL_NAME = "sy_tcp_server_delete";

type Stored = Omit<Server, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes TCP servers.
 *
 * create gives each new server a pending status. It throws a ValidationError if a
 * server is invalid, its rack does not exist, or another server holds its key.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "servers"
> {
  /**
   * Builds requests that move servers between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "tcp_server",
      name: "tcp.server",
      table: "TCP servers",
      prose: "TCP server",
      path: "/tcp/server",
      records: "servers",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: serverZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...server }: Server): Stored => server,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(group.MEMBER_LINES, d, req.where),
        serverComputed: (req) => serverComputed(group.MEMBER_LINES, req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }
}
