// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/command/Keyboard.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Fragment, type ReactElement, useEffect, useState } from "react";

import { type Group, GROUPS, resolveBindings } from "@/app/command/commands";
import { Search, useSearch } from "@/app/command/Search";
import { matches } from "@/app/command/sections";
import { Command } from "@/feature/command";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Page } from "@/platform/page";
import { Settings } from "@/platform/settings";
import { Session } from "@/session";

interface Item {
  command: Command.Command;
  group: Group;
  /** The keys that run the command, as a person set them or by default. */
  keys: string[];
  changed: boolean;
}

const normalize = (text: string): string => Shortcut.format(Shortcut.parse(text));

const sameKeys = (a: string[], b: string[]): boolean =>
  a.length === b.length && a.every((text, i) => normalize(text) === normalize(b[i]));

// Undo, copy, and the keys of a tab work in every place, and a key of a command that
// the window provides runs wherever no area takes it.
const everywhere = ({ command, group }: Item): boolean =>
  group.everywhere === true || command.Handler != null;

const linked = (a: Group, b: Group): boolean =>
  a === b ||
  a.overlaps?.includes(b.name) === true ||
  b.overlaps?.includes(a.name) === true;

const overlaps = (a: Item, b: Item): boolean =>
  everywhere(a) || everywhere(b) || linked(a.group, b.group);

const FUNCTION_KEY = /^F([1-9]|1[0-2])$/;

// Control keys in schematics take F1 to F12, alone or with Shift.
const isControlKey = ({ key, mod, control, alt }: Shortcut.Chord): boolean =>
  FUNCTION_KEY.test(key) && !mod && !control && !alt;

const MODIFIER_KEYS = ["Shift", "Control", "Alt", "Meta"];

interface KeysProps {
  keys: string[];
  singleKeysDisabled: boolean;
}

const Keys = ({ keys, singleKeysDisabled }: KeysProps): ReactElement => {
  if (keys.length === 0)
    return (
      <Text.Text level="small" color={8}>
        Add keys
      </Text.Text>
    );
  return (
    <Flex.Box x align="center" gap="small" el="span">
      {keys.map((text, i) => {
        const off = singleKeysDisabled && Command.isSingleKey(text);
        return (
          <Fragment key={text}>
            {i > 0 && (
              <Text.Text level="small" color={8} el="span">
                or
              </Text.Text>
            )}
            <Shortcut.Text
              binding={Shortcut.parse(text)}
              level="small"
              el="span"
              className={CSS.cls(off && CSS.BEM("keyboard", "key", "off"))}
              title={off ? "Off while single-key shortcuts are off" : undefined}
            />
          </Fragment>
        );
      })}
    </Flex.Box>
  );
};

interface RecorderProps {
  onKeyDown: (e: KeyboardEvent) => void;
}

// Listens before the Shortcut provider, so a key that a person records runs nothing.
const Recorder = ({ onKeyDown }: RecorderProps): null => {
  useEffect(() => {
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [onKeyDown]);
  return null;
};

type State =
  | { step: "idle" }
  | { step: "recording"; refused: boolean }
  | { step: "conflict"; binding: string; others: Item[] };

const IDLE: State = { step: "idle" };
const RECORDING: State = { step: "recording", refused: false };

interface ConflictProps {
  binding: string;
  others: Item[];
  onReplace: () => void;
  onCancel: () => void;
}

const Conflict = ({
  binding,
  others,
  onReplace,
  onCancel,
}: ConflictProps): ReactElement => (
  <Flex.Box
    x
    align="center"
    justify="between"
    gap="medium"
    wrap
    className={CSS.BE("keyboard", "conflict")}
  >
    <Flex.Box x align="center" gap="small" wrap>
      <Icon.Warning />
      <Shortcut.Text binding={Shortcut.parse(binding)} level="small" el="span" />
      <Text.Text level="small" color={10}>
        runs {others.map(({ command }) => command.commandName).join(" and ")}.
      </Text.Text>
    </Flex.Box>
    <Flex.Box x align="center" gap="small">
      <Button.Button size="small" variant="text" onClick={onCancel}>
        Cancel
      </Button.Button>
      <Button.Button size="small" variant="filled" autoFocus onClick={onReplace}>
        Replace
      </Button.Button>
    </Flex.Box>
  </Flex.Box>
);

interface RowProps {
  item: Item;
  items: Item[];
  singleKeysDisabled: boolean;
}

const Row = ({ item, items, singleKeysDisabled }: RowProps): ReactElement => {
  const { os } = Shortcut.useContext();
  const dispatch = Session.useDispatch();
  const [state, setState] = useState<State>(IDLE);
  const { command, keys, changed } = item;
  const name = command.commandName;
  // Keys equal to the defaults are stored as no change, so the reset button hides.
  const setKeys = (target: Command.Command, next: string[]): void => {
    if (sameKeys(next, target.keys)) dispatch(Session.Shortcut.resetKeys(target.key));
    else dispatch(Session.Shortcut.setKeys({ command: target.key, keys: next }));
  };
  const take = (binding: string, others: Item[]): void => {
    for (const other of others)
      setKeys(
        other.command,
        other.keys.filter((text) => normalize(text) !== binding),
      );
    setKeys(command, [binding]);
    setState(IDLE);
  };
  const handleKeyDown = (e: KeyboardEvent): void => {
    if (MODIFIER_KEYS.includes(e.key)) return;
    // Tab moves the focus on, which ends the recording.
    if (e.key === "Tab") return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") {
      setState(IDLE);
      return;
    }
    const [chord] = Shortcut.eventChords(e, os);
    if (chord == null) return;
    if (isControlKey(chord)) {
      setState({ step: "recording", refused: true });
      return;
    }
    const binding = Shortcut.format([chord]);
    const others = items.filter(
      (other) =>
        other !== item &&
        other.keys.some((text) => normalize(text) === binding) &&
        overlaps(item, other),
    );
    if (others.length === 0) take(binding, []);
    else setState({ step: "conflict", binding, others });
  };
  const recording = state.step === "recording";
  return (
    <Flex.Box y>
      <Flex.Box
        x
        align="center"
        justify="between"
        gap="medium"
        className={CSS.BE("keyboard", "row")}
      >
        <Text.Text color={10}>{name}</Text.Text>
        <Flex.Box x align="center" gap="small">
          {recording && keys.length > 0 && (
            <Button.Button
              size="small"
              variant="text"
              // Keeps the focus on the keys, so the recording goes on until the click.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => {
                setKeys(command, []);
                setState(IDLE);
              }}
            >
              Remove keys
            </Button.Button>
          )}
          {changed && !recording && (
            <Button.Button
              size="small"
              variant="text"
              tooltip="Reset to default"
              aria-label={`Reset the keys of ${name}`}
              onClick={() => dispatch(Session.Shortcut.resetKeys(command.key))}
            >
              <Icon.Reset />
            </Button.Button>
          )}
          <Button.Button
            size="small"
            variant={recording ? "outlined" : "text"}
            className={CSS.cls(
              CSS.BE("keyboard", "keys"),
              recording && CSS.BEM("keyboard", "keys", "recording"),
            )}
            aria-label={`Change the keys of ${name}`}
            onClick={() => setState(recording ? IDLE : RECORDING)}
            onBlur={() => {
              if (recording) setState(IDLE);
            }}
          >
            {recording ? (
              <Text.Text level="small" color={10}>
                Press keys
              </Text.Text>
            ) : (
              <Keys keys={keys} singleKeysDisabled={singleKeysDisabled} />
            )}
          </Button.Button>
        </Flex.Box>
      </Flex.Box>
      {recording && <Recorder onKeyDown={handleKeyDown} />}
      {state.step === "recording" && state.refused && (
        <Text.Text level="small" status="error" className={CSS.BE("keyboard", "note")}>
          F1 to F12 are kept for control keys in schematics. Add a modifier other than
          Shift.
        </Text.Text>
      )}
      {state.step === "conflict" && (
        <Conflict
          binding={state.binding}
          others={state.others}
          onReplace={() => take(state.binding, state.others)}
          onCancel={() => setState(IDLE)}
        />
      )}
    </Flex.Box>
  );
};

interface GroupViewProps {
  group: Group;
  items: Item[];
  all: Item[];
  searching: boolean;
  singleKeysDisabled: boolean;
}

const GroupView = ({
  group,
  items,
  all,
  searching,
  singleKeysDisabled,
}: GroupViewProps): ReactElement => {
  const [open, setOpen] = useState(true);
  const shown = open || searching;
  return (
    <Flex.Box y empty>
      <Header.Group open={shown} onOpenChange={setOpen}>
        {group.name}
        <Text.Text level="tiny" color={9}>
          {items.length}
        </Text.Text>
      </Header.Group>
      {shown &&
        items.map((item) => (
          <Row
            key={item.command.key}
            item={item}
            items={all}
            singleKeysDisabled={singleKeysDisabled}
          />
        ))}
    </Flex.Box>
  );
};

/**
 * The keyboard settings: a switch for single-key shortcuts, and every command with its
 * keys, which a person can search, change, and reset.
 */
export const Keyboard = (): ReactElement => {
  const { keys, singleKeysDisabled } = Session.Shortcut.useSelect();
  const dispatch = Session.useDispatch();
  const confirm = Modals.useConfirm();
  const { props: search } = useSearch();
  const bindings = resolveBindings({ keys });
  const items: Item[] = GROUPS.flatMap((group) =>
    group.commands.map((command) => ({
      command,
      group,
      keys: bindings[command.key] ?? [],
      changed: keys[command.key] != null,
    })),
  );
  const searching = search.keys != null || search.term.trim().length > 0;
  const shown = items.filter((item) =>
    search.keys != null
      ? item.keys.some((text) => normalize(text) === search.keys)
      : matches(item.command.commandName, search.term),
  );
  const handleResetAll = (): void => {
    void confirm({
      message: "Reset every keyboard shortcut?",
      description: "Each command gets its default keys back. You cannot undo this.",
      confirm: { variant: "warning", label: "Reset all" },
    }).then((ok) => {
      if (ok === true) dispatch(Session.Shortcut.resetAllKeys());
    });
  };
  return (
    <>
      <Page.Card>
        <Settings.Entry
          label="Single-key shortcuts"
          description="Shortcuts that use one letter, number, or symbol key, such as R to rotate a symbol. Turn them off when they get in the way of a screen reader or voice control."
        >
          <Input.Switch
            aria-label="Single-key shortcuts"
            value={!singleKeysDisabled}
            onChange={(on) => dispatch(Session.Shortcut.setSingleKeysDisabled(!on))}
          />
        </Settings.Entry>
      </Page.Card>
      <Flex.Box y gap="medium">
        <Flex.Box x align="center" gap="medium">
          <Flex.Box x align="center" className={CSS.BE("keyboard", "search")}>
            <Search {...search} size="medium" />
          </Flex.Box>
          <Button.Button
            variant="outlined"
            disabled={Object.keys(keys).length === 0}
            onClick={handleResetAll}
          >
            Reset all
          </Button.Button>
        </Flex.Box>
        <Page.Card flush>
          <Flex.Box y gap="tiny" className={CSS.BE("keyboard", "list")}>
            {GROUPS.map((group) => {
              const inGroup = shown.filter((item) => item.group === group);
              if (inGroup.length === 0) return null;
              return (
                <GroupView
                  key={group.name}
                  group={group}
                  items={inGroup}
                  all={items}
                  searching={searching}
                  singleKeysDisabled={singleKeysDisabled}
                />
              );
            })}
            {shown.length === 0 && (
              <Text.Text color={9} className={CSS.BE("keyboard", "empty")}>
                No shortcuts match
              </Text.Text>
            )}
          </Flex.Box>
        </Page.Card>
      </Flex.Box>
    </>
  );
};
