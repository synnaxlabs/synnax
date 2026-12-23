// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel } from "@synnaxlabs/client";

import { Panel } from "@/platform/panel";

export const TAB_TYPE = "selector";

export const createEmptyTab = (): panel.NewTab => ({
  variant: "view",
  type: TAB_TYPE,
});

export const useOpenTab = (): (() => void) => {
  const openTab = Panel.useOpenTab();
  return () => openTab(createEmptyTab());
};

/** The tab type of the picker that offers only visualizations. */
export const VISUALIZATION_TAB_TYPE = "visualizationSelector";

/** Returns a function that opens the picker of visualizations in a new tab. */
export const useOpenVisualizationTab = (): (() => void) => {
  const openTab = Panel.useOpenTab();
  return () => openTab({ variant: "view", type: VISUALIZATION_TAB_TYPE });
};
