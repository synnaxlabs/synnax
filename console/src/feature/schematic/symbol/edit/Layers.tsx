// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Enumeration, Schematic } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { NONE } from "@/feature/schematic/symbol/edit/CommandInspector";
import { HandleList } from "@/feature/schematic/symbol/edit/HandleList";
import { ItemList } from "@/feature/schematic/symbol/edit/ItemList";
import { PartList, type PartListProps } from "@/feature/schematic/symbol/edit/PartList";
import { type Selection, WHOLE } from "@/feature/schematic/symbol/edit/Selection";
import { useValues } from "@/feature/schematic/symbol/edit/useValues";
import { Spec } from "@/feature/schematic/symbol/spec";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;

/** Tab is a tab of the layers panel. */
export type Tab = "drawing" | "data";

interface StateDetailProps {
  state: schematic.symbol.State;
}

// StateDetail names the enumeration that names the values of a state.
const StateDetail = ({ state }: StateDetailProps): ReactNode => {
  const key = state.type === "enumeration" ? state.enumeration : undefined;
  const res = Enumeration.useResult(key == null ? null : { key });
  if (state.type === "number") return "Number";
  if (key == null) return "No enumeration";
  return res.data?.name ?? "";
};

interface CommandDetailProps {
  command: schematic.symbol.Command;
}

// CommandDetail names the value that a command sends, by the enumeration of its state
// when it has one.
const CommandDetail = ({ command }: CommandDetailProps): ReactNode => {
  const values = useValues(command.state ?? NONE);
  if (command.value.type === "ask") return "Asks for a value";
  const { value } = command.value;
  const named = values.list.find((v) => v.value === value)?.name;
  return `Sends ${named ?? value}`;
};

export interface LayersProps extends Pick<
  PartListProps,
  "actions" | "onShapeHover" | "canvasHover"
> {
  selection: Selection;
  onSelect: (selection: Selection) => void;
  tab: Tab;
  onTabChange: (tab: Tab) => void;
  onAddHandle: () => void;
  onPartHover: (part?: string) => void;
}

/**
 * Layers lists what the symbol holds: the parts and handles of its drawing, and the
 * states and commands of its data.
 */
export const Layers = ({
  selection,
  onSelect,
  tab,
  onTabChange,
  onAddHandle,
  onPartHover,
  ...rest
}: LayersProps): ReactElement => {
  const states = Form.useFieldValue(path.data.states);
  const commands = Form.useFieldValue(path.data.commands);
  const picked = (type: Exclude<Selection["type"], "drawing">) =>
    selection.type !== "drawing" && selection.type === type ? selection.key : undefined;
  const drawing = (
    <>
      <PartList
        {...rest}
        members={selection.type === "drawing" ? selection : null}
        onSelect={(members) => onSelect({ type: "drawing", ...members })}
        onHover={onPartHover}
      />
      <HandleList
        value={picked("handle")}
        onChange={(key) => onSelect(key == null ? WHOLE : { type: "handle", key })}
        onAddHandle={onAddHandle}
      />
    </>
  );
  const data = (
    <>
      <ItemList
        title="States"
        noun="state"
        items={states}
        label={(s) => s.name}
        name={(key) => path.data.states[key].name}
        detail={(s) => <StateDetail state={s} />}
        add={Spec.addState}
        remove={Spec.removeState}
        value={picked("state")}
        onChange={(key) => onSelect(key == null ? WHOLE : { type: "state", key })}
      />
      <ItemList
        title="Commands"
        noun="command"
        items={commands}
        label={(c) => c.name}
        name={(key) => path.data.commands[key].name}
        detail={(c) => <CommandDetail command={c} />}
        add={Spec.addCommand}
        remove={Spec.removeCommand}
        value={picked("command")}
        onChange={(key) => onSelect(key == null ? WHOLE : { type: "command", key })}
      />
    </>
  );
  return (
    <Flex.Box y empty className={CSS.BE("symbol-editor", "layers")}>
      <Tabs.Frame value={tab} onChange={(t: string) => onTabChange(t as Tab)} grow y>
        <Tabs.Selector sizing="fixed" className={CSS.BE("symbol-editor", "tabs")}>
          <Tabs.Tab itemKey="drawing">
            <Icon.Shape.Path />
            <Text.Text>Drawing</Text.Text>
          </Tabs.Tab>
          <Tabs.Tab itemKey="data">
            <Icon.Variable />
            <Text.Text>Data</Text.Text>
          </Tabs.Tab>
        </Tabs.Selector>
        {/* The part list stays mounted, so it keeps its open parts and opens the part
            of a shape picked on the canvas while the data shows. */}
        <Tabs.Content
          itemKey="drawing"
          keepMounted
          className={CSS.BE("symbol-editor", "lists")}
        >
          {drawing}
        </Tabs.Content>
        <Tabs.Content
          itemKey="data"
          keepMounted
          className={CSS.BE("symbol-editor", "lists")}
        >
          {data}
        </Tabs.Content>
      </Tabs.Frame>
    </Flex.Box>
  );
};
