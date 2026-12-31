// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, id } from "@synnaxlabs/x";

import { createOf, reduceAll } from "@/ni/device/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/ni/device/actions.gen";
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
} from "@/ni/device/types.gen";
import { LINES } from "@/ni/device/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ni/device/where.gen";
import { statused } from "@/statused";
import { task } from "@/task";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ni_device_set";
export const ACTION_CHANNEL_NAME = "sy_ni_device_action_set";
export const DELETE_CHANNEL_NAME = "sy_ni_device_delete";

type Stored = Omit<Device, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config, task.RefitConfig {}

/**
 * Client creates, retrieves, updates, and deletes NI devices.
 *
 * create gives each new device a pending status. It throws a ValidationError if a
 * device is invalid, its key exists, or its rack does not exist.
 */
export class Client extends statused.GroupedClient<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "devices"
> {
  private readonly config: ClientConfig;

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "ni_device",
      name: "ni.device",
      table: "NI devices",
      prose: "NI device",
      path: "/ni/device",
      records: "devices",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: deviceZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(LINES, d, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
    this.config = cfg;
  }

  /**
   * Renames the device.
   * @throws {NotFoundError} if the device does not exist.
   * @throws {PathError} if the name is empty or has whitespace at an end.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached device until the Core echoes them, and sends them
   * to the Core to apply in one transaction. Each action edits only its path, so
   * concurrent edits to different fields both survive. Paths and values take the
   * snake_case form that the Core stores.
   * @throws {Error} if the cached device cannot hold an action, before any send.
   * @throws {NotFoundError} if the device does not exist, even for no actions.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  override async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    const acts = array.toArray(actions);
    // The Controller skips an empty batch, but the Core checks that the key exists.
    if (acts.length === 0) await this.send(key, acts, id.create());
    else await super.dispatch(key, acts);
  }

  /**
   * Gives the device the hardware of another device, such as the unit that takes the
   * place of a broken one, then deletes the other device. The device keeps its name,
   * tasks, and channels. Start its tasks again to use the new hardware.
   *
   * The new device can be another model. A channel that the model has a port for stays
   * at its port. Give each other channel an entry in `ports`: a port, or none to switch
   * it off. A dry run lists these channels in `unfit`.
   * @returns what changed in the tasks of the device. It is empty when the devices have
   * the same model.
   * @throws {NotFoundError} if either device or a channel does not exist.
   * @throws {PathError} if the devices differ in rack, or a channel that does not fit
   * is not in `ports`.
   * @throws {ValidationError} if a task uses the replacement.
   */
  async replace(
    key: Key,
    replacement: Key,
    options: task.RefitOptions = {},
  ): Promise<task.Refit> {
    const res = await task.sendRefit(
      this.config.unary,
      this.config,
      "/ni/device/replace",
      key,
      replacement,
      options,
    );
    if (options.dryRun === true) return res;
    await this.cacheReplaced(key, replacement);
    if (task.changedTask(res)) await this.config.refreshTasks(resourceID(key));
    return res;
  }
}
