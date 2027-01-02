// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
import { task } from "@/task";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_labjack_device_set";
export const ACTION_CHANNEL_NAME = "sy_labjack_device_action_set";
export const DELETE_CHANNEL_NAME = "sy_labjack_device_delete";

type Stored = Omit<Device, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config, task.RefitConfig {}

/**
 * Client creates, retrieves, updates, and deletes LabJack devices.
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
      request: statused.grouped({ cursor, compareCursors, matches, serverComputed }),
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
      "/labjack/device/replace",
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
