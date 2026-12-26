// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/toolbar/Palette.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export interface PaletteProps extends Flex.BoxProps {
  /** Whether a click on an item changes the selection to it, which a frame shows. */
  changing?: boolean;
}

/** The pictures of what a person can drag into a visualization, or change to. */
export const Palette = ({
  changing = false,
  className,
  ...rest
}: PaletteProps): ReactElement => (
  <Flex.Box
    empty
    className={CSS.cls(
      CSS.BE("toolbar", "palette"),
      changing && CSS.M("changing"),
      className,
    )}
    {...rest}
  />
);

export interface PaletteListProps extends Omit<List.ScrollProps, "x" | "wrap"> {}

/** The scrolling grid of the items of a {@link Palette}. */
export const PaletteList = ({ className, ...rest }: PaletteListProps): ReactElement => (
  <List.Scroll
    x
    wrap
    className={CSS.cls(CSS.BE("toolbar", "palette-list"), className)}
    {...rest}
  />
);

/** Gives an element that is not a {@link PaletteItem} the look of one. */
export const PALETTE_ITEM_CLASS = CSS.BE("toolbar", "palette-item");

export interface PaletteItemProps extends List.ItemProps<string> {}

/** One item of a {@link PaletteList}: a picture above a name of up to two lines. */
export const PaletteItem = ({ className, ...rest }: PaletteItemProps): ReactElement => (
  <List.Item
    className={CSS.cls(PALETTE_ITEM_CLASS, className)}
    align="center"
    gap="tiny"
    y
    {...rest}
  />
);
