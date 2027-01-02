// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List as Base } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { compare } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Command } from "@/platform/command";
import { Palette } from "@/platform/palette";

const ListItem = (props: Base.ItemProps<string>): ReactElement | null => {
  const Cmd = Base.useItem<string, Command.Command>(props.itemKey);
  if (Cmd == null) return null;
  return <Cmd {...props} />;
};

const listItem = Component.renderProp(ListItem);

const emptyContent = (
  <Text.Text status="disabled" center level="h4">
    <Icon.Terminal />
    No commands found
  </Text.Text>
);

export const PREFIX = ">";

export interface ListProps extends Palette.ListProps<Command.Command> {
  commands: Command.Command[];
}

interface VisibleCommands {
  data: Command.Command[];
  /** The name each command shows now, by its key. */
  names: Map<string, string>;
}

const useVisibleCommands = (commands: Command.Command[]): VisibleCommands => {
  "use no memo"; // Calls hooks per command; commands is a fixed module-level list.
  const visibilities = commands.map((cmd) => cmd.useVisible());
  const names = new Map(commands.map((cmd) => [cmd.key, cmd.useName()]));
  return { data: commands.filter((_, i) => visibilities[i]), names };
};

export const List = ({ commands, ...rest }: ListProps): ReactElement => {
  const { data, names } = useVisibleCommands(commands);
  const nameOf = ({ key, commandName }: Command.Command): string =>
    names.get(key) ?? commandName;
  const listProps = Base.useStaticData<string, Command.Command>({
    data,
    sort: compare.by(nameOf),
    texts: (command) => Command.searchTexts(command, nameOf(command)),
  });
  return (
    <Palette.BaseList
      {...listProps}
      {...rest}
      prefix={PREFIX}
      listItem={listItem}
      emptyContent={emptyContent}
    />
  );
};
List.displayName = "Command.List";

export interface HandlersProps {
  commands: Command.Command[];
  /**
   * The keys of the commands that a menu or a button runs, which the window provides
   * with no keys.
   */
  menu?: string[];
}

const NO_MENU: string[] = [];

/**
 * Provides the commands that the window runs, so their keys and menu items work. Mount
 * one in each window, inside the area that an open modal turns off.
 */
export const Handlers = ({ commands, menu = NO_MENU }: HandlersProps): ReactElement => (
  <>
    {commands.map(
      ({ key, Handler }) =>
        Handler != null && <Handler key={key} inMenu={menu.includes(key)} />,
    )}
  </>
);
