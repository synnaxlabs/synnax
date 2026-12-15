// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group } from "@/group";
import { createOf, reduceAll } from "@/labjack/device/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/labjack/device/actions.gen";
import {
  type Device,
  deviceZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/labjack/device/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/labjack/device/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_labjack_device_set";
export const ACTION_CHANNEL_NAME = "sy_labjack_device_action_set";
export const DELETE_CHANNEL_NAME = "sy_labjack_device_delete";

type Stored = Omit<Device, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, updates, and deletes LabJack devices.
 *
 * create gives each new device a pending status. It throws a ValidationError if a
 * device is invalid, its key exists, or its rack does not exist.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "devices"
> {
  /**
   * Builds requests that move devices between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "labjack_device",
      name: "labjack.device",
      table: "LabJack devices",
      prose: "LabJack device",
      path: "/labjack/device",
      records: "devices",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: deviceZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...device }: Device): Stored => device,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(group.MEMBER_LINES, d, req.where),
        serverComputed: (req) => serverComputed(group.MEMBER_LINES, req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }

  /**
   * Renames the device.
   * @throws {NotFoundError} if the device does not exist.
   * @throws {PathError} if the name is empty.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }
}
