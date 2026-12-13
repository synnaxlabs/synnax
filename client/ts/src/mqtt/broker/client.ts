// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group } from "@/group";
import { createOf, reduceAll } from "@/mqtt/broker/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/mqtt/broker/actions.gen";
import {
  type Broker,
  brokerZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/mqtt/broker/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/mqtt/broker/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_mqtt_broker_set";
export const DELETE_CHANNEL_NAME = "sy_mqtt_broker_delete";
export const ACTION_CHANNEL_NAME = "sy_mqtt_broker_action_set";

type Stored = Omit<Broker, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes MQTT brokers.
 *
 * create gives each new broker a pending status. It throws a ValidationError if a
 * broker is invalid or its key exists, or if its rack, password, or certificates do not
 * exist.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "brokers"
> {
  /**
   * Builds requests that move brokers between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "mqtt_broker",
      name: "mqtt.broker",
      table: "MQTT brokers",
      prose: "MQTT broker",
      path: "/mqtt/broker",
      records: "brokers",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: brokerZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...broker }: Broker): Stored => broker,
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
