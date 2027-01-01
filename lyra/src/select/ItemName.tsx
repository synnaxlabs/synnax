// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { NameEditor, useOptionNameEdit } from "@/select/NameEditor";
import { Text } from "@/text";

const ITEM_NAME_CLASS = CSS.BE("select", "item-name");

/** Returns whether the option shows an {@link ItemName}. */
export const hasItemName = (option: HTMLElement): boolean =>
  option.getElementsByClassName(ITEM_NAME_CLASS).length > 0;

/** Props for {@link ItemName}. */
export interface ItemNameProps extends Omit<
  Text.TextProps<"span">,
  "children" | "defaultEl" | "el"
> {
  /** The key of the {@link Item} that the name is of. */
  itemKey: record.Key;
  children?: string;
}

/**
 * The name of an option, which the `editName` of the option's menu edits in place. The
 * name fades at its end when it outruns the option.
 */
export const ItemName = ({
  itemKey,
  className,
  children,
  ...rest
}: ItemNameProps): ReactElement => {
  const edit = useOptionNameEdit();
  const editing = children != null && edit?.key === itemKey.toString();
  return (
    <Text.Text
      overflow="fade"
      // Text squares a lone glyph as an icon.
      square={false}
      {...rest}
      el="span"
      className={CSS.cls(ITEM_NAME_CLASS, className)}
    >
      {editing ? <NameEditor edit={edit}>{children}</NameEditor> : children}
    </Text.Text>
  );
};
