// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import type { Icon } from "@synnaxlabs/lyra/icon";
import type { List } from "@synnaxlabs/lyra/list";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import type { FC, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";

export interface CommandProps extends List.ItemProps<string> {}

/**
 * What a command is for, in the order that the shortcut sheet lists its groups: the
 * jobs of one view, then those of every view. The toolbars, a long group that never
 * splits, come last, so that the columns end near the same line.
 */
export const JOBS = [
  "Arrange",
  "Order",
  "Selection",
  "Edit",
  "View",
  "Tabs",
  "General",
  "Toolbars",
] as const;

export type Job = (typeof JOBS)[number];

export interface Command extends FC<CommandProps> {
  key: string;
  commandName: string;
  /** The name that the palette shows now, which can follow a state. */
  useName: () => string;
  icon: Icon.ReactElement;
  /** The keys that run the command, such as "Mod+Shift+P". */
  keys: string[];
  /** Other words that a search finds the command by. */
  aliases: string[];
  /** The group of the shortcut sheet that lists the command. */
  job: Job;
  /** What a person does first to use the keys, unless they work everywhere. */
  requires?: string;
  /**
   * Whether the palette lists the command. A command that an area provides is visible
   * only while an active area provides it.
   */
  useVisible: () => boolean;
  /**
   * Provides the command to the window while it is visible and a key or a menu runs it.
   * Mount it once per window. Undefined when an area provides the command.
   */
  Handler?: FC<HandlerProps>;
}

export interface HandlerProps {
  /**
   * Whether a menu or a button runs the command, so the window provides it with no
   * keys.
   */
  inMenu?: boolean;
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
      <span className={CSS.BE("palette", "icon")}>{icon}</span>
      {name}
    </Text.Text>
    {endContent != null && <Flex.Box x>{endContent}</Flex.Box>}
  </Palette.ListItem>
);

/**
 * @param shownName - The name that the palette shows now. Defaults to the command's
 * name.
 * @returns the texts that a search for the command reads: the name that shows, the
 * command's name when it differs, then its aliases. It leaves out the key, whose words
 * a person never sees.
 */
export const searchTexts = (
  { commandName, aliases }: Command,
  shownName: string = commandName,
): [name: string, ...others: string[]] =>
  shownName === commandName
    ? [commandName, ...aliases]
    : [shownName, commandName, ...aliases];

const NO_KEYS: string[] = [];

const NO_ALIASES: string[] = [];

const NO_RESERVED: string[] = [];

const NO_SET_KEYS: Record<string, string[]> = {};

const normalize = (text: string): string => Shortcut.format(Shortcut.parse(text));

/**
 * @returns whether the binding starts with a key that types a character with no
 * modifier but Shift, such as "R" or "?". WCAG 2.1.4 lets a person turn these off.
 */
export const isSingleKey = (text: string): boolean => {
  const [first] = Shortcut.parse(text);
  if (first == null || first.mod || first.control || first.alt) return false;
  return first.key.length === 1 || first.key === "Space" || first.key === "Plus";
};

export interface BindingsParams {
  /** Bindings, such as "Mod+W", that no command may take. */
  reserved?: string[];
  /** The keys a person set, by command. They replace the command's default keys. */
  keys?: Record<string, string[]>;
  /** Drops each binding that starts with a key that types a character alone. */
  singleKeysDisabled?: boolean;
}

/**
 * Returns the keys of each command, for a Shortcut.Provider. A command that has keys by
 * default or by a person's choice gets an entry, which is empty when none remain, so
 * the entry also turns off the provider's default keys for the command.
 */
export const createBindings = (
  commands: Command[],
  {
    reserved = NO_RESERVED,
    keys: setKeys = NO_SET_KEYS,
    singleKeysDisabled = false,
  }: BindingsParams = {},
): Record<string, string[]> => {
  const blocked = new Set(reserved.map(normalize));
  return Object.fromEntries(
    commands
      .filter(({ key, keys }) => keys.length > 0 || setKeys[key] != null)
      .map(({ key, keys }): [string, string[]] => [
        key,
        (setKeys[key] ?? keys).filter(
          (text) =>
            !blocked.has(normalize(text)) && !(singleKeysDisabled && isSingleKey(text)),
        ),
      ]),
  );
};

const useAlwaysVisible = (): boolean => true;

const useNoKey = (): undefined => undefined;

/**
 * Keeps a command that an area provides out of the palette, while its keys still run
 * it. Use it for a command that acts on what has the focus, since the palette takes the
 * focus when it opens.
 */
export const useHidden = (): boolean => false;

export interface CreateParams {
  key: string;
  name: string;
  /**
   * Returns the name that the palette shows now, for a command whose action follows a
   * state, such as "Exit full screen". Settings and the shortcut sheet always show
   * `name`, so it names both actions. Defaults to `name`.
   */
  useName?: () => string;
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
  /**
   * Up to three other words that a person may type to find the command, such as
   * "preferences" for "Open settings". Leave out the words of the name.
   */
  aliases?: string[];
  /**
   * The group of the shortcut sheet that lists the command. Defaults to "General",
   * which holds only commands that work in every view.
   */
  job?: Job;
  /**
   * What a person does first to use the keys, such as "Click a log". The shortcut sheet
   * shows it when a search finds only keys that do not work now. Name the click that
   * gives a view the focus, since "Open a log" can be true while another tab has it.
   * Leave it out when the keys work everywhere.
   */
  requires?: string;
}

export const create = ({
  key,
  name,
  useName = () => name,
  icon,
  useOnSelect,
  useOnKey,
  useVisible = useAlwaysVisible,
  keys = NO_KEYS,
  aliases = NO_ALIASES,
  job = "General",
  requires,
}: CreateParams): Command => {
  const useRun = (): (() => void) => {
    const { run } = Shortcut.useContext();
    return () => {
      run(key);
    };
  };
  const useSelect = useOnSelect ?? useRun;
  const Cmd: Command = (listProps) => {
    const handleSelect = useSelect();
    const shownName = useName();
    const { bindings, commandOf } = Shortcut.useContext();
    const onSelect = () => handleSelect();
    // The palette lists every command at once, so it hides a key that runs another
    // command now, such as Mod+W on the window while a tab has focus.
    const [binding] = bindings(key);
    const runs = binding == null ? undefined : commandOf(binding);
    return (
      <ListItem
        {...listProps}
        name={shownName}
        icon={icon}
        onSelect={onSelect}
        endContent={
          binding != null && (runs == null || runs === key) ? (
            <Shortcut.Text binding={binding} level="small" color={9} />
          ) : undefined
        }
      />
    );
  };
  Cmd.key = key;
  Cmd.commandName = name;
  Cmd.useName = useName;
  Cmd.icon = icon;
  Cmd.keys = keys;
  Cmd.aliases = aliases;
  Cmd.job = job;
  Cmd.requires = requires;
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
  const useKey = useOnKey ?? useNoKey;
  // A menu runs the palette's action, and a key runs its own.
  const Active = (): null => {
    const handleSelect = useOnSelect();
    const handleKey = useKey();
    Shortcut.useCommand(key, handleSelect, { onKey: handleKey });
    return null;
  };
  const Visible = (): ReactElement | null => (useVisible() ? <Active /> : null);
  // A person can give keys to a command that has none by default, so every command the
  // window provides gets a handler. It mounts only while a key, a menu, or a button
  // runs the command.
  const Handler = ({ inMenu = false }: HandlerProps): ReactElement | null => {
    const { bindings } = Shortcut.useContext();
    return inMenu || bindings(key).length > 0 ? <Visible /> : null;
  };
  Cmd.Handler = Handler;
  return Cmd;
};
