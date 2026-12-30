// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/select/Buttons.css";

import type { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Flex } from "@/flex";
import { Input } from "@/input";
import { Frame, type FrameProps } from "@/select/Frame";
import { ButtonsContext, type ButtonsVariant } from "@/select/scope";
import { Text } from "@/text";
import { Tooltip } from "@/tooltip";

export interface ButtonsProps<K extends record.Key = record.Key>
  extends
    Omit<Flex.BoxProps, "onSelect" | "onChange">,
    Omit<
      FrameProps<K, record.Keyed<K>>,
      | "getItem"
      | "subscribe"
      | "data"
      | "virtual"
      | "itemHeight"
      | "overscan"
      | "onFetchMore"
      | "selectedFirst"
      | "pinned"
      | "cursor"
      | "searchText"
      | "searchVariant"
      | "onReselect"
      | "replaceOnSingle"
    > {
  /** Whether the buttons ignore clicks and keys. */
  disabled?: boolean;
  /** Whether to render the buttons flat and inert, for use inside a preview. */
  preview?: boolean;
  /**
   * "text" (the default) spaces the buttons like tabs: the unselected ones are plain
   * text and only the selected one carries a chassis. "outlined" packs bordered
   * buttons into one control, for controls that float over a canvas. "card" splits
   * the width between bordered cards that stack an icon, a title, and a description.
   */
  variant?: ButtonsVariant;
}

/**
 * A row of toggle buttons acting as one selection, one per {@link Item} child. Use it
 * in place of a dropdown when the options are few and fixed.
 *
 * @example
 * <Select.Buttons value={mode} onChange={setMode}>
 *   <Select.Item itemKey="fast">Fast</Select.Item>
 * </Select.Buttons>
 */
export const Buttons = <K extends record.Key = record.Key>({
  value,
  onChange,
  allowNone,
  multiple,
  keysActive,
  closeDialogOnSelect = false,
  autoSelectOnNone,
  initialHover,
  moveX,
  disabled,
  preview = false,
  variant = "text",
  className,
  children,
  ...rest
}: ButtonsProps<K>): ReactElement => {
  // Type assertion here because there are weird unions from these being widened to
  // their full types and then TS not being able to prove that they are compatible.
  const selectionProps = {
    allowNone,
    multiple,
    value,
    onChange,
    keysActive: disabled === true ? false : keysActive,
    closeDialogOnSelect,
    autoSelectOnNone,
    initialHover,
    moveX,
  } as FrameProps<K, record.Keyed<K>>;
  const isEmpty = value == null || (Array.isArray(value) && value.length === 0);
  const itemStatus = Input.useItemStatus({}, variant === "outlined" && !preview);
  const ctx = {
    disabled,
    preview,
    variant,
    status: itemStatus.status,
    "aria-invalid": itemStatus["aria-invalid"],
    "aria-describedby": itemStatus["aria-describedby"],
  };
  const text = variant === "text";
  const card = variant === "card";
  const group = (
    <Flex.Box
      x
      pack={variant === "outlined"}
      gap={text ? "tiny" : card ? "medium" : undefined}
      className={CSS.cls(
        className,
        CSS.B("select-btns"),
        CSS.BM("select-btns", variant),
      )}
      {...rest}
    >
      {preview && isEmpty ? <Text.Text color={8}>None</Text.Text> : children}
    </Flex.Box>
  );
  return (
    <Frame<K, record.Keyed<K>> {...selectionProps}>
      <ButtonsContext value={ctx}>
        {itemStatus.tooltip == null ? (
          group
        ) : (
          <Tooltip.Dialog hide={itemStatus.hideTooltip}>
            {itemStatus.tooltip}
            {group}
          </Tooltip.Dialog>
        )}
      </ButtonsContext>
    </Frame>
  );
};
