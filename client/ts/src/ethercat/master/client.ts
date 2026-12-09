// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/ethercat/master/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/ethercat/master/actions.gen";
import {
  type Key,
  keyZ,
  type Master,
  masterZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/ethercat/master/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ethercat/master/where.gen";
import { group } from "@/group";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ethercat_master_set";
export const ACTION_CHANNEL_NAME = "sy_ethercat_master_action_set";
export const DELETE_CHANNEL_NAME = "sy_ethercat_master_delete";

type Stored = Omit<Master, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, and deletes EtherCAT masters.
 *
 * create gives each new master a pending status. It throws a ValidationError if a
 * master is invalid, its rack does not exist, or a master with its key exists.
 *
 * delete also deletes the slaves on the buses of the masters.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "masters"
> {
  /**
   * Builds requests that move masters between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "ethercat_master",
      name: "ethercat.master",
      table: "EtherCAT masters",
      prose: "EtherCAT master",
      path: "/ethercat/master",
      records: "masters",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: masterZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...master }: Master): Stored => master,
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
