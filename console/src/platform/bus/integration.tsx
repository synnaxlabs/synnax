// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";

import type { ReadSchemas } from "@/platform/bus/read";
import type { WriteSchemas } from "@/platform/bus/write";
import { Command } from "@/platform/command";
import { Device } from "@/platform/device";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

export interface CreateIntegrationParams {
  /** The first word of the make's task types, such as "tcp". */
  prefix: string;
  /** The make's name inside a sentence, such as "serial" or "TCP". */
  name: string;
  network: Pick<Device.Network, "icon" | "make">;
  /** Lists the devices a new task can run on. Legacy devices of the make by default. */
  retrieveDevices?: Task.CreateUseCreateParams["retrieveDevices"];
  read: ReadSchemas;
  write: WriteSchemas;
}

const useVisible = () => Access.useCreateGranted(task.TYPE_RESOURCE_ID);

/**
 * Returns what the Console registers for a make: its task integration, its palette
 * commands, the context menu items of its devices, and the items that create its tasks
 * for one device.
 */
export const createIntegration = ({
  prefix,
  name,
  network: { icon, make },
  retrieveDevices,
  read,
  write,
}: CreateIntegrationParams) => {
  const kinds = [
    { verb: "read", label: "Read", schemas: read },
    { verb: "write", label: "Write", schemas: write },
  ].map(({ verb, label, schemas }) => {
    const type = schemas.type.value;
    const title = `${strings.capitalize(name)} ${verb} task`;
    const useCreate = Task.createUseCreate({
      getInitialValues: ({ deviceKey, config }) => {
        const cfg = schemas.config.parse(config ?? {});
        if (deviceKey != null) cfg.device = deviceKey;
        return { name: title, type, config: cfg };
      },
      deviceMake: make,
      retrieveDevices,
    });
    const selectable: Selector.Selectable = {
      type,
      title,
      label,
      icon,
      useOnSelect: useCreate,
    };
    return { verb, useCreate, selectable };
  });
  const plotRead: Task.PlotChannels = (config) =>
    read.config
      .parse(config)
      .entries.filter(({ disabled }) => !disabled)
      .flatMap(({ icd, messages }) => Task.readChannels(icd, messages));
  const INTEGRATION: Task.Integration = {
    prefix,
    name: strings.capitalize(name),
    icon,
    selectables: kinds.map(({ selectable }) => selectable),
    plotChannels: { [read.type.value]: plotRead },
  };
  const COMMANDS = kinds.map(({ verb, useCreate }) =>
    Command.create({
      key: `${prefix}_create_${verb}_task`,
      name: `Create ${name} ${verb} task`,
      icon,
      useOnSelect: useCreate,
      useVisible,
    }),
  );
  const taskItems = kinds.map(({ verb, useCreate }) =>
    Device.createTaskContextMenuItem({
      itemKey: `${prefix}.${verb}Task`,
      label: `Create ${verb} task`,
      useCreate,
    }),
  );
  const ContextMenuItems = (props: Device.ContextMenuItemsProps) => (
    <>
      <Device.EditConnectionMenuItem {...props} />
      <Menu.Divider />
      <Device.TaskContextMenuItems {...props} items={taskItems} />
    </>
  );
  return { INTEGRATION, COMMANDS, ContextMenuItems, TASK_ITEMS: taskItems };
};
