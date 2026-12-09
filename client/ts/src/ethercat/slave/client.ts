// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/ethercat/slave/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/ethercat/slave/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Slave,
  slaveZ,
  type Status,
  statusZ,
} from "@/ethercat/slave/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ethercat/slave/where.gen";
import { group } from "@/group";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ethercat_slave_set";
export const ACTION_CHANNEL_NAME = "sy_ethercat_slave_action_set";
export const DELETE_CHANNEL_NAME = "sy_ethercat_slave_delete";

type Stored = Omit<Slave, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, and deletes EtherCAT slaves.
 *
 * create gives each new slave a pending status. It throws a ValidationError if a slave
 * is invalid, its rack or master does not exist, or a slave with its key exists.
 *
 * delete leaves the deleted keys in the bus order of each master.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "slaves"
> {
  /**
   * Builds requests that move slaves between groups. The Core refuses every move into
   * a group, because a slave sits on its master.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "ethercat_slave",
      name: "ethercat.slave",
      table: "EtherCAT slaves",
      prose: "EtherCAT slave",
      path: "/ethercat/slave",
      records: "slaves",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: slaveZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...slave }: Slave): Stored => slave,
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
