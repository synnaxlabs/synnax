// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Spec } from "@/feature/schematic/symbol/spec";

const path = Schematic.Symbol.formPath;

type Interaction = schematic.symbol.Interaction;
type Kind = schematic.symbol.InteractionType | "none";

const TOGGLE_NEEDS_PAIR =
  "A toggle needs two commands on one state that send different fixed values.";

const NO_COMMAND = "Add a command first.";

interface CommandSelectProps {
  label: string;
  value: string;
  onChange: (key: string) => void;
  commands: schematic.symbol.Command[];
}

const CommandSelect = ({
  label,
  value,
  onChange,
  commands,
}: CommandSelectProps): ReactElement => (
  <Select.Simple<string>
    resourceName="command"
    value={value}
    onChange={onChange}
    allowNone={false}
    triggerProps={{ "aria-label": label }}
  >
    {commands.map((c) => (
      <Select.Item<string> key={c.key} itemKey={c.key}>
        {c.name}
      </Select.Item>
    ))}
  </Select.Simple>
);

export interface ClickFieldsProps {
  /** part is the part that the click is on, or undefined for the whole drawing. */
  part: Spec.Target;
  onAddCommand: () => void;
}

/**
 * ClickFields edit what a click on a part does: nothing, send one command, or toggle
 * between two. They offer only the commands that the Core accepts.
 */
export const ClickFields = ({ part, onAddCommand }: ClickFieldsProps): ReactElement => {
  const states = Form.useFieldValue(path.data.states);
  const commands = Form.useFieldValue(path.data.commands);
  const interactions = Form.useFieldValue(path.data.interactions);
  const { set, insert, remove } = Form.useContext();
  const click = interactions.find((i) => i.part === part);
  const write = (next: Interaction) => {
    if (click == null) insert(path.data.interactions, next, interactions.at(-1)?.key);
    else set(path.data.interactions[click.key], next);
  };
  const symbol = { states, commands };
  const toggleable = commands.filter(
    (c) => Spec.nextPartners(symbol, c.key).length > 0,
  );
  const first =
    click == null
      ? commands.at(0)?.key
      : click.type === "fire"
        ? click.command
        : click.commands[0];
  const toggle = (key: string, command: string, second?: string): Interaction => {
    const pairs = Spec.nextPartners(symbol, command);
    const partner = pairs.find((p) => p.key === second) ?? pairs.at(0);
    if (partner == null) throw new Error(`command ${command} has no toggle partner`);
    return { type: "next", key, part, commands: [command, partner.key] };
  };
  const handleKindChange = (kind: Kind) => {
    if (kind === "none") {
      if (click != null) remove(path.data.interactions[click.key]);
      return;
    }
    const key = click?.key ?? `click-${id.create()}`;
    if (kind === "fire") {
      if (first == null) throw new Error("a click cannot send with no command");
      return write({ type: "fire", key, part, command: first });
    }
    const from =
      first != null && Spec.nextPartners(symbol, first).length > 0
        ? first
        : toggleable[0].key;
    write(toggle(key, from));
  };
  const partners =
    click?.type === "next" ? Spec.nextPartners(symbol, click.commands[0]) : [];
  return (
    <>
      <Input.Item label="On click" padHelpText={false}>
        <Flex.Box y gap="small">
          <Select.Buttons<Kind>
            aria-label="On click"
            value={click?.type ?? "none"}
            onChange={handleKindChange}
          >
            <Select.Item<Kind> itemKey="none">Nothing</Select.Item>
            <Select.Item<Kind>
              itemKey="fire"
              disabled={commands.length === 0}
              tooltip={commands.length === 0 ? NO_COMMAND : undefined}
            >
              Send
            </Select.Item>
            <Select.Item<Kind>
              itemKey="next"
              disabled={toggleable.length === 0}
              tooltip={toggleable.length === 0 ? TOGGLE_NEEDS_PAIR : undefined}
            >
              Toggle
            </Select.Item>
          </Select.Buttons>
          {commands.length === 0 && (
            <Flex.Box x align="center" gap="small">
              <Text.Text level="small" color={8}>
                A click sends a command.
              </Text.Text>
              <Button.Button variant="text" size="small" onClick={onAddCommand}>
                Add command
              </Button.Button>
            </Flex.Box>
          )}
        </Flex.Box>
      </Input.Item>
      {click?.type === "fire" && (
        <Input.Item label="Command" padHelpText={false}>
          <CommandSelect
            label="Command"
            value={click.command}
            onChange={(command) => write({ ...click, command })}
            commands={commands}
          />
        </Input.Item>
      )}
      {click?.type === "next" && (
        <Input.Item label="Between" padHelpText={false}>
          <Flex.Box y gap="small">
            <CommandSelect
              label="First command"
              value={click.commands[0]}
              onChange={(command) =>
                write(toggle(click.key, command, click.commands[1]))
              }
              commands={toggleable}
            />
            <CommandSelect
              label="Second command"
              value={click.commands[1]}
              onChange={(command) =>
                write({ ...click, commands: [click.commands[0], command] })
              }
              commands={partners}
            />
          </Flex.Box>
        </Input.Item>
      )}
    </>
  );
};
