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
import type { Menu } from "@synnaxlabs/lyra/menu";

export interface MenuProps {
  /** The keys of the channels the menu acts on. */
  keys: channel.Key[];
  /** Edits the name that the menu opened over. Absent where no name can be edited. */
  editName?: Menu.EditName;
}

/** Renders the context menu of channels. */
export type RenderMenu = Component.RenderProp<MenuProps>;

/**
 * MenuProvider gives each channel select below it the context menu of a channel, on its
 * options and on its chosen channels.
 */
export const [MenuProvider, useMenu] = context.create<RenderMenu | null>({
  defaultValue: null,
  displayName: "Channel.MenuContext",
});
