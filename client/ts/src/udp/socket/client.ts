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
import { createOf, reduceAll } from "@/udp/socket/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/udp/socket/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Socket,
  socketZ,
  type Status,
  statusZ,
} from "@/udp/socket/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/udp/socket/where.gen";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_udp_socket_set";
export const ACTION_CHANNEL_NAME = "sy_udp_socket_action_set";
export const DELETE_CHANNEL_NAME = "sy_udp_socket_delete";

type Stored = Omit<Socket, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes UDP sockets.
 *
 * create gives each new socket a disabled status, since nothing monitors a UDP socket.
 * It throws a ValidationError if a socket is invalid, its rack does not exist, or
 * another socket holds its key.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "sockets"
> {
  /**
   * Builds requests that move sockets between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "udp_socket",
      name: "udp.socket",
      table: "UDP sockets",
      prose: "UDP socket",
      path: "/udp/socket",
      records: "sockets",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: socketZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...socket }: Socket): Stored => socket,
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
