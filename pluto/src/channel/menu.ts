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

export interface MenuProps {
  /** The keys of the channels the menu acts on. */
  keys: channel.Key[];
}

/** Renders the context menu of channels. */
export type RenderMenu = Component.RenderProp<MenuProps>;

const [Context, useContext] = context.create<RenderMenu | null>({
  defaultValue: null,
  displayName: "Channel.MenuContext",
});

/**
 * MenuProvider gives each channel select below it the context menu of a channel, on its
 * options and on its chosen channels.
 */
export const MenuProvider = Context;

/** @returns the context menu of channels, or null outside a {@link MenuProvider}. */
export const useMenu = (): RenderMenu | null => useContext();
