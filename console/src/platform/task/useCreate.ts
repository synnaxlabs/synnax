// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type device,
  DisconnectedError,
  type panel,
  type rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";

import { Panel } from "@/platform/panel";
import type { GetInitialValues } from "@/platform/task/Form";

export interface CreateParams {
  deviceKey?: device.Key;
  /** The devices of a task that uses several, in place of deviceKey. */
  deviceKeys?: device.Key[];
  rackKey?: rack.Key;
  config?: unknown;
}

export interface CreateUseCreateParams<S extends task.Schemas = task.Schemas> {
  getInitialValues: GetInitialValues<S>;
  /** The make of the devices the task runs on. */
  deviceMake?: string;
  /**
   * Lists at most `limit` devices the task can run on, on the given rack if there is
   * one. Used in place of deviceMake.
   */
  retrieveDevices?: (
    client: Synnax,
    params: { rack?: rack.Key; limit: number },
  ) => Promise<Array<{ key: device.Key; configured: boolean }>>;
}

export interface UseCreateProps {
  tabKey?: panel.TabKey;
}

export interface UseCreate {
  (props?: UseCreateProps): (params?: CreateParams) => void;
}

/**
 * Creates a draft task row of the given type: rack 0 unless a rack or device rack is
 * given, no start command issued. With no device and no config, the task takes the
 * only device it can run on, if exactly one exists and it is configured. The write is
 * untyped: a draft holds a work-in-progress config, so the type's config schema is
 * enforced by the form and at deploy, not here.
 * @returns The created task.
 */
const create = async <S extends task.Schemas = task.Schemas>({
  client,
  getInitialValues,
  deviceMake,
  retrieveDevices,
  deviceKey,
  deviceKeys,
  rackKey,
  config,
}: CreateParams &
  CreateUseCreateParams<S> & { client: Synnax }): Promise<task.Task> => {
  const retrieve: CreateUseCreateParams["retrieveDevices"] =
    retrieveDevices ??
    (deviceMake == null
      ? undefined
      : async (c, { limit }) => await c.devices.retrieve({ make: deviceMake, limit }));
  if (deviceKey == null && deviceKeys == null && config == null && retrieve != null) {
    const devices = await retrieve(client, { rack: rackKey, limit: 2 });
    // Picking a device in the form opens its configure dialog; a preset one skips it.
    if (devices.length === 1 && devices[0].configured) deviceKey = devices[0].key;
  }
  // Initial values carry the zero payload's empty key; the row must mint its own.
  const {
    status: _,
    key: __,
    ...initial
  } = await getInitialValues({
    client,
    deviceKey,
    deviceKeys: array.toArray(deviceKeys ?? deviceKey),
    config,
  });
  return await client.tasks.create({ ...initial, rack: rackKey ?? initial.rack ?? 0 });
};

/**
 * Builds the hook that creates a task of the given type and opens it for
 * editing. The returned callback creates a draft row and swaps the current
 * tab to the task's resource.
 */
export const createUseCreate = <S extends task.Schemas = task.Schemas>({
  getInitialValues,
  deviceMake,
  retrieveDevices,
}: CreateUseCreateParams<S>): UseCreate => {
  const useCreate: UseCreate = ({ tabKey }: UseCreateProps = {}) => {
    const client = PSynnax.use();
    const openTab = Panel.useOpenTab();
    const handleError = Status.useErrorHandler();
    return ({ deviceKey, deviceKeys, rackKey, config }: CreateParams = {}) => {
      handleError(async () => {
        if (client == null) throw new DisconnectedError();
        const created = await create({
          client,
          getInitialValues,
          deviceMake,
          retrieveDevices,
          deviceKey,
          deviceKeys,
          rackKey,
          config,
        });
        openTab({
          variant: "resource",
          resource: task.resourceID(created.key),
          key: tabKey,
        });
      }, "Failed to create task");
    };
  };
  return useCreate;
};
