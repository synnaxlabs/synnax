// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/can/bus/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/can/bus/actions.gen";
import {
  type Bus,
  busZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/can/bus/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/can/bus/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_can_bus_set";
export const ACTION_CHANNEL_NAME = "sy_can_bus_action_set";
export const DELETE_CHANNEL_NAME = "sy_can_bus_delete";

type Stored = Omit<Bus, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes CAN buses.
 *
 * create gives each new bus a pending status. It throws a ValidationError if a bus is
 * invalid, its rack does not exist, or another bus holds its key.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "buses"
> {
  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "can_bus",
      name: "can.bus",
      table: "CAN buses",
      prose: "CAN bus",
      path: "/can/bus",
      records: "buses",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: busZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...bus }: Bus): Stored => bus,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(d, req.where),
        serverComputed: (req) => serverComputed(req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }
}
