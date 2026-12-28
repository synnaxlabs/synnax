// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/logix/controller/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/logix/controller/actions.gen";
import {
  type Controller,
  controllerZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/logix/controller/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/logix/controller/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_logix_controller_set";
export const ACTION_CHANNEL_NAME = "sy_logix_controller_action_set";
export const DELETE_CHANNEL_NAME = "sy_logix_controller_delete";

type Stored = Omit<Controller, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes Logix controllers.
 *
 * create gives each new controller a pending status. It throws a ValidationError if a
 * controller is invalid, its rack does not exist or does not run Logix, or another
 * controller holds its key.
 */
export class Client extends statused.GroupedClient<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "controllers"
> {
  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "logix_controller",
      name: "logix.controller",
      table: "Logix controllers",
      prose: "Logix controller",
      path: "/logix/controller",
      records: "controllers",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: controllerZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: statused.grouped({ cursor, compareCursors, matches, serverComputed }),
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }
}
