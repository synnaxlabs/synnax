// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Icon } from "@synnaxlabs/lyra/icon";
import type { Resize } from "@synnaxlabs/lyra/resize";
import type { ReactElement } from "react";

import { Command } from "@/platform/command";

export interface Toolbar extends Pick<Resize.SingleProps, "sizeBounds"> {
  key: string;
  content: ReactElement;
  initialSize?: number;
  icon: Icon.ReactElement;
  tooltip: string;
  /**
   * The name of the toolbar inside a sentence, such as "ranges", or "Arcs" for a Synnax
   * name. The palette names the toolbar's command with it.
   */
  name: string;
  /** Keys that toggle the toolbar, such as "Alt+C". A quick second press pins it. */
  keys: string[];
  useVisible?: () => boolean;
}

/**
 * The keys of the toolbars the subject may open. Calls every toolbar's own visibility
 * hook, so items has to be a module-level constant to keep the hook order stable.
 */
export const useVisibleKeys = (items: Toolbar[]): Set<string> => {
  "use no memo"; // Calls a hook per item, so the item list sets the hook order.
  return new Set(
    // eslint-disable-next-line react-hooks/rules-of-hooks
    items.filter(({ useVisible }) => useVisible?.() ?? true).map(({ key }) => key),
  );
};

/** @returns the key of the command that toggles the toolbar. */
export const toggleCommand = ({ key }: Pick<Toolbar, "key">): string =>
  `nav_toggle_${key}`;

/** @returns the command that toggles the toolbar, which its nav item provides. */
export const createCommand = ({ key, icon, name, keys }: Toolbar): Command.Command =>
  Command.create({
    key: toggleCommand({ key }),
    name: `Toggle ${name} toolbar`,
    aliases: ["show", "hide", "sidebar"],
    icon,
    keys,
    job: "Toolbars",
  });
