// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/control/Legend.css";

import { Color } from "@synnaxlabs/lyra/color";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { color, location, record, type state, type sticky } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/css";
import { Control } from "@/telem/control";
import { Legend as Base } from "@/vis/legend";

const focus = (store: Control.Parts.Store, parts: string[] | null): void =>
  store.setFocus(parts);

const BESIDE = {
  targetCorner: location.CENTER_RIGHT,
  dialogCorner: location.CENTER_LEFT,
};

interface EntryProps {
  group: Control.Parts.Group;
  color?: color.Color;
  onColorChange: (color?: color.Color) => void;
  onPickerVisibleChange: state.Setter<boolean>;
}

/** @returns the sentence about the parts of a line, and what its icon does to them. */
const describeEntry = (
  { holder, items }: Control.Parts.Group,
  idle: boolean,
): string => {
  const one = items.length === 1;
  const parts = one ? items[0].name : `${items.length}`;
  const state = Control.Parts.describe(holder);
  // A symbol can have no name.
  const sentence = parts === "" ? state : `${state.slice(0, -1)} of ${parts}.`;
  if (idle) return sentence;
  const which = one ? "it" : `all ${items.length}`;
  if (holder.mine) return `${sentence} Click to return ${which}.`;
  if (!Control.Parts.isLocked(holder)) return `${sentence} Click to take ${which}.`;
  const they = one ? "It" : "They";
  if (holder.absolute) return `${sentence} ${they} can\u2019t be taken.`;
  return `${sentence} Only absolute control can take ${one ? "it" : "them"}.`;
};

const Entry = ({
  group,
  color,
  onColorChange,
  onPickerVisibleChange,
}: EntryProps): ReactElement => {
  const { holder, items } = group;
  const { disabled, takeParts, returnParts } = Control.Parts.useActions();
  const parts = items.map(({ key }) => key);
  const pointer = Control.Parts.usePointing(parts, focus);
  const pointed = Control.Parts.useRead((s) =>
    items.some(({ key }) => s.getPointed() === key),
  );
  const text = describeEntry(group, disabled);
  const inert = disabled || Control.Parts.isLocked(holder);
  return (
    <Flex.Box
      x
      align="center"
      gap="small"
      className={CSS.cls(
        CSS.BE("control-legend", "entry"),
        pointed === true && CSS.BEM("control-legend", "entry", "pointed"),
      )}
      {...pointer}
    >
      <Control.Parts.HolderButton
        holder={holder}
        className={CSS.cls(inert && CSS.BEM("control-legend", "icon", "inert"))}
        aria-label={text}
        tooltip={text}
        tooltipLocation={BESIDE}
        onClick={(e) => {
          if (inert || e.detail > 1) return;
          if (holder.mine) returnParts(parts);
          else takeParts(parts);
        }}
      />
      <Dialog.Frame onVisibleChange={onPickerVisibleChange} grow>
        <Dialog.Trigger
          size="tiny"
          variant="text"
          hideCaret
          grow
          className={CSS.BE("control-legend", "name")}
          textColor={holder.mine ? 11 : 10}
          tooltip="Change color"
          tooltipLocation={BESIDE}
        >
          {holder.mine ? "You" : holder.name}
          {holder.absolute && (
            <Text.Text level="small" color={9}>
              Absolute
            </Text.Text>
          )}
          <Text.Text
            level="small"
            color={9}
            variant="numeric"
            className={CSS.BE("control-legend", "count")}
          >
            {items.length}
          </Text.Text>
        </Dialog.Trigger>
        <Dialog.Dialog aria-label="Color picker">
          <Color.Picker
            value={color}
            fallback={holder.color}
            onChange={onColorChange}
          />
        </Dialog.Dialog>
      </Dialog.Frame>
    </Flex.Box>
  );
};

export interface LegendProps extends Omit<
  Base.ContainerProps,
  "value" | "onChange" | "children"
> {
  position?: sticky.XY;
  onPositionChange?: (position: sticky.XY) => void;
  /** colors holds the colors that a person picked, by the color key of the holder. */
  colors?: Record<string, color.Crude>;
  onColorsChange?: (colors: Record<string, color.Color>) => void;
}

/**
 * Legend lists who has control of the parts of a schematic, with absolute control on
 * its own line. Pointing at a line keeps only its parts bright, and a click on its icon
 * takes or returns all of them.
 */
export const Legend = ({
  position,
  onPositionChange,
  colors: crudeColors = {},
  onColorsChange,
  className,
  ...rest
}: LegendProps): ReactElement | null => {
  const colors = record.map(crudeColors, (c) => color.construct(c));
  const groups = Control.Parts.useRead((s) => s.getGroups()) ?? [];
  const [pickerVisible, setPickerVisible] = useState(false);
  if (groups.length === 0) return null;
  const handleColorChange = (key: string, picked?: color.Color): void => {
    const next = { ...colors };
    if (picked == null) delete next[key];
    else next[key] = picked;
    onColorsChange?.(next);
  };
  return (
    <Base.Container
      {...rest}
      className={CSS.cls(CSS.B("control-legend"), className)}
      draggable={!pickerVisible}
      value={position}
      onChange={onPositionChange}
      empty
    >
      {groups.map((group) => {
        const { key, colorKey, absolute } = group.holder;
        return (
          <Entry
            key={`${key} ${absolute}`}
            group={group}
            color={colors[colorKey]}
            onColorChange={(picked) => handleColorChange(colorKey, picked)}
            onPickerVisibleChange={setPickerVisible}
          />
        );
      })}
    </Base.Container>
  );
};
