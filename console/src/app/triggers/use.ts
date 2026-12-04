// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel } from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Panel as PPanel } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { useRef } from "react";

import { Palette } from "@/app/palette";
import { Vis } from "@/app/vis";
import { Panel } from "@/feature/panel";
import { Schematic } from "@/feature/schematic";
import { ContextMenu } from "@/platform/context-menu";
import { Panel as PlatformPanel } from "@/platform/panel";
import { Selector } from "@/platform/selector";
import { Session } from "@/session";

const PREVENT_DEFAULT_ON: Triggers.Trigger[] = [
  Palette.SEARCH_TRIGGER,
  Palette.COMMAND_TRIGGER,
  ["Control", "MouseLeft"],
  PPanel.CLOSE_TRIGGER,
  // Browsers bind Ctrl+G to find next and Ctrl+Shift+G to find previous.
  Triggers.GROUP,
  Triggers.UNGROUP,
  // Chrome binds Cmd+Option+C to inspect elements.
  ...Object.values(Schematic.PROPERTIES_TRIGGERS),
];

// Browsers act on these before the page sees them, so no hint may advertise them.
const BROWSER_RESERVED: Triggers.Trigger[] = [
  ["Control", "T"],
  ["Control", "Shift", "T"],
  ["Control", "N"],
  ["Control", "Shift", "N"],
  ["Control", "W"],
  ["Control", "Shift", "W"],
  ["Control", "Tab"],
  ["Control", "Shift", "Tab"],
];

const createProviderProps = (
  engine: Session.Runtime.Engine,
): Triggers.ProviderProps => ({
  preventDefaultOn: PREVENT_DEFAULT_ON,
  preventDefaultOptions: { double: true },
  reserved: engine === "tauri" ? [] : BROWSER_RESERVED,
});

export const PROVIDER_PROPS = createProviderProps(Session.Runtime.ENGINE);

const OVERLAY_TRIGGERS: Triggers.Trigger[] = [PPanel.OVERLAY_TRIGGER];
const ESCAPE_TRIGGERS: Triggers.Trigger[] = [Triggers.ESCAPE];
const CLOSE_TRIGGERS: Triggers.Trigger[] = [PPanel.CLOSE_TRIGGER];
const RENAME_TRIGGERS: Triggers.Trigger[] = [ContextMenu.RENAME_TRIGGER];
const CREATE_TAB_TRIGGERS: Triggers.Trigger[] = [PPanel.CREATE_TAB_TRIGGER];
const OPEN_WINDOW_TRIGGERS: Triggers.Trigger[] = [Panel.OPEN_WINDOW_TRIGGER];

const CLOSE_WINDOW_TIMEOUT = TimeSpan.milliseconds(350);

export const use = (): void => {
  const sessionDispatch = Session.useDispatch();
  const getSelectedPanel = Session.Panel.useGetSelected();
  const getIsOverlaid = Session.Panel.useGetIsOverlaid();
  const getFocusedTab = Session.Panel.useGetFocusedTab();
  const { dispatch } = PPanel.useDispatch();
  const openWindow = Panel.useOpenWindow();
  const closeWindowTimeout = useRef<ReturnType<typeof setTimeout> | null>(null);
  const createTabEnabled = Vis.useSelectorVisible();
  const canEditPanel = PlatformPanel.useCanEditActive();
  const openSelector = Selector.useOpenTab();
  // Double, not loose: a quick second press still toggles, and Shift+Control+L, which
  // locks a schematic symbol, does not.
  Triggers.use({
    triggers: OVERLAY_TRIGGERS,
    double: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start") return;
      if (getIsOverlaid()) {
        sessionDispatch(Session.Panel.stopOverlaying({}));
        return;
      }
      const focused = getFocusedTab();
      if (focused != null) sessionDispatch(Session.Panel.startOverlaying({}));
    },
  });
  Triggers.use({
    triggers: ESCAPE_TRIGGERS,
    double: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start" || !getIsOverlaid()) return;
      sessionDispatch(Session.Panel.stopOverlaying({}));
    },
  });
  Triggers.use({
    triggers: CLOSE_TRIGGERS,
    loose: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start") {
        if (stage === "end" && closeWindowTimeout.current != null) {
          clearTimeout(closeWindowTimeout.current);
          closeWindowTimeout.current = null;
        }
        return;
      }
      const panelKey = getSelectedPanel();
      const focused = getFocusedTab();
      if (panelKey != null && focused != null) {
        if (canEditPanel == null) return;
        if (canEditPanel) {
          if (getIsOverlaid()) sessionDispatch(Session.Panel.stopOverlaying({}));
          dispatch({
            key: panelKey,
            actions: [panel.removeTab({ key: focused })],
          });
          return;
        }
      }
      // A page cannot close the tab that holds it.
      if (Session.Runtime.ENGINE !== "tauri") return;
      closeWindowTimeout.current = setTimeout(
        () => sessionDispatch(Drift.closeWindow({})),
        CLOSE_WINDOW_TIMEOUT.milliseconds,
      );
    },
  });
  Triggers.use({
    triggers: RENAME_TRIGGERS,
    loose: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start") return;
      const focused = getFocusedTab();
      if (focused == null) return;
      PlatformPanel.editTabName(focused);
    },
  });
  Triggers.use({
    triggers: OPEN_WINDOW_TRIGGERS,
    loose: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start" || Session.Runtime.ENGINE !== "tauri") return;
      openWindow(getSelectedPanel());
    },
  });
  Triggers.use({
    triggers: CREATE_TAB_TRIGGERS,
    loose: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start" || !createTabEnabled) return;
      openSelector();
    },
  });
};
