// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";

import type { ReadSchemas } from "@/platform/bus/read";
import { Command } from "@/platform/command";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

export interface CreateReadTaskParams {
  /** Is the first word of the task types of the make, such as "tcp". */
  prefix: string;
  /** Names the make inside a sentence, such as "serial" or "TCP". */
  name: string;
  icon: Icon.ReactElement;
  deviceMake: string;
  schemas: ReadSchemas;
}

/**
 * Returns the parts of a read task that the Console registers: the hook that creates
 * a draft, the selectable, the task integration, and the palette commands.
 */
export const createReadTask = ({
  prefix,
  name,
  icon,
  deviceMake,
  schemas,
}: CreateReadTaskParams) => {
  const type = schemas.type.value;
  const title = `${strings.capitalize(name)} read task`;
  const useCreateRead = Task.createUseCreate<ReadSchemas>({
    getInitialValues: ({ deviceKey, config }) => {
      const cfg = schemas.config.parse(config ?? {});
      if (deviceKey != null) cfg.device = deviceKey;
      return { name: title, type, config: cfg };
    },
    deviceMake,
  });
  const ReadSelectable: Selector.Selectable = {
    type,
    title,
    label: "Read",
    icon,
    useOnSelect: useCreateRead,
  };
  const plotChannels: Task.PlotChannels = (config) =>
    schemas.config
      .parse(config)
      .entries.filter(({ disabled }) => !disabled)
      .flatMap(({ icd, messages }) => Task.readChannels(icd, messages));
  const INTEGRATION: Task.Integration = {
    prefix,
    name: strings.capitalize(name),
    icon,
    selectables: [ReadSelectable],
    plotChannels: { [type]: plotChannels },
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
  return { useCreateRead, ReadSelectable, INTEGRATION, COMMANDS };
};
