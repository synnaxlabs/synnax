// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import type { Theming } from "@synnaxlabs/lyra/theming";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import {
  type color as xcolor,
  compare,
  type optional,
  type state,
} from "@synnaxlabs/x";
import {
  type HTMLAttributes,
  memo,
  type ReactElement,
  type ReactNode,
  useEffect,
  useRef,
} from "react";

import { Color } from "@/color";
import { CSS } from "@/css";

/** The class of the element of each entry. */
export const ENTRY_CLASS = CSS.B("legend-entry");

/** @returns the key of the entry that an element of {@link ENTRY_CLASS} shows. */
export const entryKeyOf = ({ dataset }: HTMLElement): string => dataset.menuKey ?? "";

export interface EntryData {
  /** The color of the swatch. An entry with no color has no swatch. */
  color?: xcolor.Crude;
  /** The stored reference that color comes from. Absent when the theme picks color. */
  pickedColor?: color.Ref;
  key: string;
  label: string;
  visible: boolean;
  /** Shown before the label, after any swatch, in a column as wide as a swatch. */
  start?: ReactNode;
  /** Shown at the right edge, before the eye. */
  end?: ReactNode;
  /** Fades the entry, as while the plot points at other lines. */
  faded?: boolean;
}

export interface EntriesProps {
  allowVisibleChange?: boolean;
  background?: Theming.Shade;
  data: optional.Optional<EntryData, "visible">[];
  /** Called with undefined when the user picks Auto. */
  onColorChange?: (key: string, color?: color.Ref) => void;
  onLabelChange?: (key: string, label: string) => void;
  /**
   * Called when the user toggles the visibility of an entry. isolated is true when the
   * user holds Alt to show only that entry.
   */
  onVisibleChange?: (key: string, visible: boolean, isolated: boolean) => void;
  /** Called with the key of the entry the pointer enters, and null when it leaves. */
  onHoverChange?: (key: string | null) => void;
  /** Sorts the entries by label. Otherwise they keep the order of data. */
  sorted?: boolean;
  /** The shade of the label of a visible entry. */
  shade?: Theming.Shade;
  colorPickerVisible?: boolean;
  onColorPickerVisibleChange?: state.Setter<boolean>;
  entryProps?: Omit<Flex.BoxProps, "background">;
  /** Keeps a start column in each entry with no swatch, so its label is indented. */
  indented?: boolean;
}

export const Entries = memo(
  ({
    data,
    allowVisibleChange = true,
    background = 1,
    entryProps,
    sorted = true,
    ...rest
  }: EntriesProps): ReactElement => (
    <>
      {(sorted ? [...data].sort(compare.by((e) => e.label)) : data).map(
        ({ key, visible = true, ...entryRest }) => (
          <Entry
            key={key}
            entry={{ key, visible, ...entryRest }}
            allowVisibleChange={allowVisibleChange}
            background={background}
            {...entryProps}
            {...rest}
          />
        ),
      )}
    </>
  ),
);
Entries.displayName = "Legend.Entries";

interface EntryProps
  extends Omit<EntriesProps, "data">, Omit<Flex.BoxProps, "background"> {
  entry: EntryData;
}

type HoverHandlers = Pick<
  HTMLAttributes<HTMLElement>,
  "onPointerEnter" | "onPointerLeave"
>;

/**
 * @returns the pointer handlers that report the hover of the legend entry with key. No
 * entry is hovered while a color picker is open. React counts the picker as a part of
 * its entry, and a picker or an entry that unmounts under the pointer gets no
 * pointerleave.
 */
export const useHover = (
  key: string,
  onHoverChange?: (key: string | null) => void,
  colorPickerVisible: boolean = false,
): HoverHandlers => {
  const hovered = useRef(false);
  const onHoverChangeRef = useSyncedRef(onHoverChange);
  useEffect(() => {
    if (colorPickerVisible) return;
    return () => {
      if (!hovered.current) return;
      hovered.current = false;
      onHoverChangeRef.current?.(null);
    };
  }, [colorPickerVisible, onHoverChangeRef]);
  if (onHoverChange == null || colorPickerVisible) return {};
  return {
    onPointerEnter: () => {
      hovered.current = true;
      onHoverChange(key);
    },
    onPointerLeave: () => {
      hovered.current = false;
      onHoverChange(null);
    },
  };
};

const Entry = ({
  allowVisibleChange = true,
  entry,
  onColorChange,
  onLabelChange,
  onVisibleChange,
  onHoverChange,
  sorted: _,
  shade = 10,
  indented = false,
  colorPickerVisible,
  onColorPickerVisibleChange,
  className,
  background,
  ...rest
}: EntryProps): ReactElement => {
  const { color, pickedColor, key, label, visible, start, end, faded = false } = entry;
  const hover = useHover(key, onHoverChange, colorPickerVisible);
  return (
    <Flex.Box
      align="center"
      className={CSS.cls(
        ENTRY_CLASS,
        faded && CSS.BM("legend-entry", "faded"),
        Menu.CONTEXT_TARGET,
        className,
      )}
      data-menu-key={key}
      gap="small"
      x
      {...hover}
      {...rest}
    >
      <Flex.Box align="center" gap="small" x className={CSS.BE("legend-entry", "body")}>
        {color != null && (
          <Color.Swatch
            draggable={false}
            onChange={
              onColorChange == null
                ? undefined
                : (c?: color.Ref) => onColorChange(key, c)
            }
            size="tiny"
            variant="text"
            value={pickedColor}
            fallback={color}
            onVisibleChange={onColorPickerVisibleChange}
          />
        )}
        {(start != null || (indented && color == null)) && (
          <span className={CSS.BE("legend-entry", "start")}>{start}</span>
        )}
        <Text.MaybeEditable
          color={visible ? shade : 7}
          className={CSS.BE("legend-entry", "label")}
          level="small"
          onChange={onLabelChange == null ? undefined : (l) => onLabelChange(key, l)}
          onDoubleClick={stopPropagation}
          overflow="fade"
          value={label}
        />
      </Flex.Box>
      {end}
      {allowVisibleChange && onVisibleChange != null && (
        <VisibleButton itemKey={key} visible={visible} onChange={onVisibleChange} />
      )}
    </Flex.Box>
  );
};

export interface VisibleButtonProps {
  itemKey: string;
  visible: boolean;
  onChange: NonNullable<EntriesProps["onVisibleChange"]>;
}

/** An eye that hides or shows an item. An Option or Alt click shows only that item. */
export const VisibleButton = ({
  itemKey,
  visible,
  onChange,
}: VisibleButtonProps): ReactElement => (
  <Button.Button
    className={CSS.B("visible-toggle")}
    aria-label={visible ? "Hide" : "Show"}
    onClick={(e) => onChange(itemKey, !visible, e.altKey)}
    onDoubleClick={stopPropagation}
    size="tiny"
    variant="glyph"
  >
    {visible ? <Icon.Visible /> : <Icon.Hidden />}
  </Button.Button>
);
