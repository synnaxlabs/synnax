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
  read: ReadSchemas;
}

/**
 * Returns what the Console registers for a make: its task integration, its palette
 * commands, and the context menu items of its devices.
 */
export const createIntegration = ({
  prefix,
  name,
  network: { icon, make },
  read,
}: CreateIntegrationParams) => {
  const readType = read.type.value;
  const readTitle = `${strings.capitalize(name)} read task`;
  const useCreateRead = Task.createUseCreate<ReadSchemas>({
    getInitialValues: ({ deviceKey, config }) => {
      const cfg = read.config.parse(config ?? {});
      if (deviceKey != null) cfg.device = deviceKey;
      return { name: readTitle, type: readType, config: cfg };
    },
    deviceMake: make,
  });
  const readSelectable: Selector.Selectable = {
    type: readType,
    title: readTitle,
    label: "Read",
    icon,
    useOnSelect: useCreateRead,
  };
  const plotRead: Task.PlotChannels = (config) =>
    read.config
      .parse(config)
      .entries.filter(({ disabled }) => !disabled)
      .flatMap(({ icd, messages }) => Task.readChannels(icd, messages));
  const INTEGRATION: Task.Integration = {
    prefix,
    name: strings.capitalize(name),
    icon,
    selectables: [readSelectable],
    plotChannels: { [readType]: plotRead },
  };
  const COMMANDS = [
    Command.create({
      key: `${prefix}_create_read_task`,
      name: `Create ${name} read task`,
      icon,
      useOnSelect: useCreateRead,
      useVisible: () => Access.useCreateGranted(task.TYPE_RESOURCE_ID),
    }),
  ];
  const taskItems = [
    Device.createTaskContextMenuItem({
      itemKey: `${prefix}.readTask`,
      label: "Create read task",
      useCreate: useCreateRead,
    }),
  ];
  const ContextMenuItems = (props: Device.ContextMenuItemsProps) => (
    <>
      <Device.EditConnectionMenuItem {...props} />
      <Menu.Divider />
      <Device.TaskContextMenuItems {...props} items={taskItems} />
    </>
  );
  return { INTEGRATION, COMMANDS, ContextMenuItems };
};
