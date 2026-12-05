// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { List } from "@synnaxlabs/lyra/list";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import type { FC, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";

export interface CommandProps extends List.ItemProps<string> {}

export interface Command extends FC<CommandProps> {
  key: string;
  commandName: string;
  /** The keys that run the command, such as "Mod+Shift+P". */
  keys: string[];
  /**
   * Whether the palette lists the command. A command that an area provides is visible
   * only while an active area provides it.
   */
  useVisible: () => boolean;
  /**
   * Provides the command to the window while it is visible, so its keys run it. Mount
   * it once per window. Undefined when the command has no keys or an area provides it.
   */
  Handler?: FC;
}

export interface ListItemProps extends Omit<Palette.ListItemProps, "children"> {
  name: string;
  onSelect: () => void;
  icon: Icon.ReactElement;
  endContent?: ReactElement;
}

const ListItem = ({
  name,
  icon,
  onSelect,
  endContent,
  itemKey,
  ...props
}: ListItemProps): ReactElement => (
  <Palette.ListItem
    justify="between"
    align="center"
    onSelect={onSelect}
    itemKey={itemKey}
    data-command-key={itemKey}
    {...props}
  >
    <Text.Text gap="medium">
      <span className={CSS.BE("palette", "icon")}>
        <Icon.Colored>{icon}</Icon.Colored>
      </span>
      {name}
    </Text.Text>
    {endContent != null && <Flex.Box x>{endContent}</Flex.Box>}
  </Palette.ListItem>
);

const NO_KEYS: string[] = [];

const NO_RESERVED: string[] = [];

const normalize = (text: string): string => Shortcut.format(Shortcut.parse(text));

/**
 * Returns the keys of each command, for a Shortcut.Provider. A command whose keys are
 * all reserved gets no entry.
 * @param reserved - Bindings, such as "Mod+W", that no command may take.
 */
export const createBindings = (
  commands: Command[],
  reserved: string[] = NO_RESERVED,
): Record<string, string[]> => {
  const blocked = new Set(reserved.map(normalize));
  return Object.fromEntries(
    commands
      .map(({ key, keys }): [string, string[]] => [
        key,
        keys.filter((text) => !blocked.has(normalize(text))),
      ])
      .filter(([, keys]) => keys.length > 0),
  );
};

const useAlwaysVisible = (): boolean => true;

/**
 * Keeps a command that an area provides out of the palette, while its keys still run
 * it. Use it for a command that acts on what has the focus, since the palette takes the
 * focus when it opens.
 */
export const useHidden = (): boolean => false;

export interface CreateParams {
  key: string;
  name: string;
  icon: Icon.ReactElement;
  /**
   * Returns the action of the command, which the window provides. Leave it out when an
   * area provides the command with Shortcut.useCommand, such as the focused tab.
   */
  useOnSelect?: () => () => void;
  /**
   * Returns the action a key press runs, when it differs from the palette's. Defaults
   * to useOnSelect.
   */
  useOnKey?: () => () => void;
  /**
   * Returns whether the palette lists the command. For a command with useOnSelect, it
   * also returns whether its keys run it.
   */
  useVisible?: () => boolean;
  /** The keys that run the command, such as "Mod+Shift+P". */
  keys?: string[];
}

export const create = ({
  key,
  name,
  icon,
  useOnSelect,
  useOnKey,
  useVisible = useAlwaysVisible,
  keys = NO_KEYS,
}: CreateParams): Command => {
  const endContent =
    keys.length > 0 ? (
      <Shortcut.Text command={key} level="small" color={9} />
    ) : undefined;
  const useRun = (): (() => void) => {
    const { run } = Shortcut.useContext();
    return () => {
      run(key);
    };
  };
  const useSelect = useOnSelect ?? useRun;
  const Cmd: Command = (listProps) => {
    const handleSelect = useSelect();
    const { bindings, commandOf } = Shortcut.useContext();
    const onSelect = () => handleSelect();
    // The palette lists every command at once, so it hides a key that runs another
    // command now, such as Mod+W on the window while a tab has focus.
    const [binding] = bindings(key);
    const runs = binding == null ? undefined : commandOf(binding);
    return (
      <ListItem
        {...listProps}
        name={name}
        icon={icon}
        onSelect={onSelect}
        endContent={runs == null || runs === key ? endContent : undefined}
      />
    );
  };
  Cmd.key = key;
  Cmd.commandName = name;
  Cmd.keys = keys;
  if (useOnSelect == null) {
    const useAvailable = (): boolean => {
      const visible = useVisible();
      const { available } = Shortcut.useContext();
      return visible && available(key);
    };
    Cmd.useVisible = useAvailable;
    return Cmd;
  }
  Cmd.useVisible = useVisible;
  if (keys.length === 0) return Cmd;
  const useKey = useOnKey ?? useOnSelect;
  const Active = (): null => {
    const handle = useKey();
    Shortcut.useCommand(key, () => handle());
    return null;
  };
  const Handler = (): ReactElement | null => (useVisible() ? <Active /> : null);
  Cmd.Handler = Handler;
  return Cmd;
};
