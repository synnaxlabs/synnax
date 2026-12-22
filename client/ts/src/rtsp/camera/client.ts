// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/rtsp/camera/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/rtsp/camera/actions.gen";
import {
  type Camera,
  cameraZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/rtsp/camera/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/rtsp/camera/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_rtsp_camera_set";
export const DELETE_CHANNEL_NAME = "sy_rtsp_camera_delete";
export const ACTION_CHANNEL_NAME = "sy_rtsp_camera_action_set";

type Stored = Omit<Camera, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, dispatches actions to, and deletes RTSP cameras.
 *
 * create gives each new camera a pending status. It throws a ValidationError if a
 * camera is invalid or its key exists, or if its rack, password, or certificates do not
 * exist.
 */
export class Client extends statused.GroupedClient<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "cameras"
> {
  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "rtsp_camera",
      name: "rtsp.camera",
      table: "RTSP cameras",
      prose: "RTSP camera",
      path: "/rtsp/camera",
      records: "cameras",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: cameraZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: statused.grouped({ cursor, compareCursors, matches, serverComputed }),
      createUnkeyed: true,
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }
}
