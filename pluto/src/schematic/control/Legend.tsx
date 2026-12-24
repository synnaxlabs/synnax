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
import {
  type color,
  location,
  type state,
  type sticky,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/css";
import { describe, isLocked } from "@/schematic/control/describe";
import { HolderButton } from "@/schematic/control/HolderButton";
import { useActions, useRead, useStore } from "@/schematic/control/Provider";
import type { Group } from "@/schematic/control/store";
import { Legend as Base } from "@/vis/legend";

const READ = TimeSpan.milliseconds(400);
const BESIDE = {
  targetCorner: location.CENTER_RIGHT,
  dialogCorner: location.CENTER_LEFT,
};

interface EntryProps {
  group: Group;
  color?: color.Color;
  onColorChange: (color?: color.Color) => void;
  onPickerVisibleChange: state.Setter<boolean>;
}

/** @returns the sentence about the parts of a line, and what its icon does to them. */
const describeEntry = ({ holder, items }: Group, idle: boolean): string => {
  const one = items.length === 1;
  const sentence = `${describe(holder).slice(0, -1)} of ${one ? items[0].name : items.length}.`;
  if (idle) return sentence;
  const which = one ? "it" : `all ${items.length}`;
  if (holder.mine) return `${sentence} Click to return ${which}.`;
  if (!isLocked(holder)) return `${sentence} Click to take ${which}.`;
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
  const store = useStore();
  const { disabled, takeParts, returnParts } = useActions();
  const [hovered, setHovered] = useState(false);
  const joined = items.map(({ key }) => key).join();
  // The effect also ends the hover of a line that goes away under the pointer.
  useEffect(() => {
    if (!hovered || store == null) return;
    const parts = joined.split(",");
    const start = TimeStamp.now();
    store.setFocus(parts);
    return () => {
      store.setFocus(null);
      if (TimeStamp.since(start).greaterThan(READ)) store.acknowledge(parts);
    };
  }, [hovered, store, joined]);
  const pointed = useRead((s) => items.some(({ key }) => s.getPointed() === key));
  const text = describeEntry(group, disabled);
  const inert = disabled || isLocked(holder);
  return (
    <Flex.Box
      x
      align="center"
      gap="small"
      className={CSS.cls(
        CSS.BE("control-legend", "entry"),
        pointed === true && CSS.BEM("control-legend", "entry", "pointed"),
      )}
      onPointerEnter={() => setHovered(true)}
      onPointerLeave={() => setHovered(false)}
    >
      <HolderButton
        holder={holder}
        className={CSS.cls(inert && CSS.BEM("control-legend", "icon", "inert"))}
        aria-label={text}
        tooltip={text}
        tooltipLocation={BESIDE}
        onClick={(e) => {
          if (inert || e.detail > 1) return;
          const parts = joined.split(",");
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
        <Dialog.Dialog>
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

const NO_GROUPS: Group[] = [];

export interface LegendProps extends Omit<
  Base.ContainerProps,
  "value" | "onChange" | "children"
> {
  position?: sticky.XY;
  onPositionChange?: (position: sticky.XY) => void;
  /** colors holds the colors that a person picked, by the color key of the holder. */
  colors?: Record<string, color.Color>;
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
  colors = {},
  onColorsChange,
  className,
  ...rest
}: LegendProps): ReactElement | null => {
  const groups = useRead((s) => s.getGroups()) ?? NO_GROUPS;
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
