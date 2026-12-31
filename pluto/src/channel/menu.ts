// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import type { ReactNode } from "react";

export interface MenuProps {
  /** The keys of the channels the menu acts on. */
  keys: channel.Key[];
  /** Items the surface puts first, such as the actions of a plot on its line. */
  primaryMenuItems?: ReactNode;
  /** Downloads the data of the channels. Without it, the download form opens. */
  onDownload?: (channels: channel.Channel[]) => void;
}

/** Renders the context menu of channels. */
export type RenderMenu = Component.RenderProp<MenuProps>;

/**
 * MenuProvider gives the context menu of a channel to what shows channels below it,
 * such as the options and the chosen channels of a select, or the legend of a plot.
 */
export const [MenuProvider, useMenu] = context.create<RenderMenu | null>({
  defaultValue: null,
  displayName: "Channel.MenuContext",
});
