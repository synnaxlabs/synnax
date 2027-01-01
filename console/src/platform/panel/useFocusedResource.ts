// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, type resource } from "@synnaxlabs/client";
import { Panel } from "@synnaxlabs/pluto";

import { Session } from "@/session";

/**
 * Returns the resource that the focused tab of the selected panel shows, or undefined
 * when that tab shows no resource. The caller re-renders when the focus or the panel
 * changes.
 */
export const useFocusedResource = (): resource.ID | undefined => {
  const panelKey = Session.Panel.useSelectSelected();
  const tabKey = Session.Panel.useSelectFocusedTab(panelKey);
  const current = Panel.useResult(panelKey == null ? null : { key: panelKey }).data;
  const tab = panel.findTab(current?.root, tabKey);
  return tab?.variant === "resource" ? tab.resource : undefined;
};
