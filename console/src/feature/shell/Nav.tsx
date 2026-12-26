// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { OS } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";
import { Shell } from "@/platform/shell";
import { Theme } from "@/platform/theme";
import { Version } from "@/platform/version";
import { Window } from "@/platform/window";
import { Session } from "@/session";

export interface NavProps {
  /** Target Core whose name and connection show; omit to hide it. */
  connection?: Shell.ConnectionCore | null;
  /** The logged-in user and the Core, shown in place of the connection text. */
  badge?: ReactNode;
  /** Buttons beside the theme toggle. */
  actions?: ReactNode;
}

/**
 * Floating chrome for pre-workspace surfaces: islands along the top edge for
 * window controls, version, connection state, and theme. Only the main desktop window
 * shows the version badge.
 */
export const Nav = ({ connection, badge, actions }: NavProps): ReactElement => {
  const os = OS.use();
  const chrome = Session.Runtime.ENGINE === "tauri" && Session.Runtime.isMainWindow();
  return (
    <Shell.Islands>
      <Flex.Box x align="center" gap="medium">
        <Window.Controls visibleIfOS="macOS" forceOS={os} />
        {chrome && (
          <Shell.Island data-tauri-drag-region>
            <Version.Badge />
          </Shell.Island>
        )}
      </Flex.Box>
      <Flex.Box x align="center" gap="medium">
        <Shell.Island
          square={actions == null && badge == null && connection == null}
          gap="small"
          className={CSS.BE("shell", "actions")}
        >
          <Theme.Toggle size="medium" textColor={9} />
          {actions}
          {badge ?? <Shell.Connection core={connection} />}
        </Shell.Island>
        {chrome && os === "Windows" && (
          <Shell.Island
            className={CSS.BE("shell", "window-buttons")}
            data-tauri-drag-region
          >
            <Window.Controls visibleIfOS="Windows" forceOS={os} />
          </Shell.Island>
        )}
      </Flex.Box>
    </Shell.Islands>
  );
};
