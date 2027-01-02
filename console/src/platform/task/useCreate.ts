// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  type panel,
  type rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { type Project, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";

import { Panel } from "@/platform/panel";
import type { GetInitialValues } from "@/platform/task/Form";

export interface CreateParams {
  deviceKey?: string;
  /** The devices of a task that uses several, in place of deviceKey. */
  deviceKeys?: string[];
  rackKey?: rack.Key;
  config?: unknown;
}

export interface CreateUseCreateParams<S extends task.Schemas = task.Schemas> {
  getInitialValues: GetInitialValues<S>;
  /** Lists the devices the task can run on, on the given rack if there is one. */
  retrieveDevices?: (
    client: Synnax,
    params: { rack?: rack.Key },
  ) => Promise<Array<Project.Member & { key: string; configured: boolean }>>;
}

export interface UseCreateProps {
  tabKey?: panel.TabKey;
}

export interface UseCreate {
  (props?: UseCreateProps): (params?: CreateParams) => void;
}

/**
 * Creates a draft task row of the given type: no rack unless a rack or device rack is
 * given, no start command issued. With no device and no config, the task takes the
 * only global device it can run on, if exactly one exists and it is configured. The
 * write is untyped: a draft holds a work-in-progress config, so the type's config
 * schema is enforced by the form and at deploy, not here.
 * @returns The created task.
 */
const create = async <S extends task.Schemas = task.Schemas>({
  client,
  getInitialValues,
  retrieveDevices,
  deviceKey,
  deviceKeys,
  rackKey,
  config,
}: CreateParams &
  CreateUseCreateParams<S> & { client: Synnax }): Promise<task.Task> => {
  if (
    deviceKey == null &&
    deviceKeys == null &&
    config == null &&
    retrieveDevices != null
  ) {
    // A new task is global, so the Core refuses a device of a project.
    const devices = (await retrieveDevices(client, { rack: rackKey })).filter(
      ({ project }) => project == null,
    );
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
  return await client.tasks.create(
    { ...initial, rack: rackKey ?? initial.rack },
    undefined,
    { renameIfTaken: true },
  );
};

/**
 * Builds the hook that creates a task of the given type and opens it for
 * editing. The returned callback creates a draft row and swaps the current
 * tab to the task's resource.
 */
export const createUseCreate = <S extends task.Schemas = task.Schemas>({
  getInitialValues,
  retrieveDevices,
}: CreateUseCreateParams<S>): UseCreate => {
  const useCreate: UseCreate = ({ tabKey }: UseCreateProps = {}) => {
    const client = PSynnax.use();
    const openTab = Panel.useOpenTab();
    const handleError = Status.useErrorHandler();
    return (params: CreateParams = {}) => {
      handleError(async () => {
        if (client == null) throw new DisconnectedError();
        const created = await create({
          ...params,
          client,
          getInitialValues,
          retrieveDevices,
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
