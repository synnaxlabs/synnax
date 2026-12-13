// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, id } from "@synnaxlabs/x";

import { group } from "@/group";
import { createOf, reduceAll } from "@/ni/chassis/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/ni/chassis/actions.gen";
import {
  type Chassis,
  chassisZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/ni/chassis/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ni/chassis/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ni_chassis_set";
export const ACTION_CHANNEL_NAME = "sy_ni_chassis_action_set";
export const DELETE_CHANNEL_NAME = "sy_ni_chassis_delete";

type Stored = Omit<Chassis, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, updates, and deletes NI chassis.
 *
 * create gives each new chassis a pending status. It throws a ValidationError if a
 * chassis is invalid, its key exists, or its rack does not exist.
 *
 * delete also deletes the devices that the chassis hold. The devices leave the device
 * cache when their deletes stream in.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "chassis"
> {
  /**
   * Builds requests that move chassis between groups. The group must sit under
   * the rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "ni_chassis",
      name: "ni.chassis",
      table: "NI chassis",
      prose: "NI chassis",
      path: "/ni/chassis",
      records: "chassis",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: chassisZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...chassis }: Chassis): Stored => chassis,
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
   * Renames the chassis.
   * @throws {NotFoundError} if the chassis does not exist.
   * @throws {PathError} if the name is empty.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached chassis until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Each action edits only its path, so
   * concurrent edits to different fields both survive. Paths and values take the
   * snake_case form that the Core stores.
   * @throws {Error} if the cached chassis cannot hold an action, before any send.
   * @throws {NotFoundError} if the chassis does not exist, even for no actions.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  override async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    const acts = array.toArray(actions);
    // The Controller skips an empty batch, but the Core checks that the key exists.
    if (acts.length === 0) await this.send(key, acts, id.create());
    else await super.dispatch(key, acts);
  }
}
