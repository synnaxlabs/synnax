// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { SECTIONS, VIS_SECTIONS } from "@/app/selector/selectables";
import type { Panel } from "@/platform/panel";
import { Selector as Base } from "@/platform/selector";

const Selector = Base.create({
  sections: SECTIONS,
  icon: <Icon.Component />,
  tabTitle: "Create component",
  text: "Create component",
  searchPlaceholder: "Search components",
});

const VisualizationSelector = Base.create({
  sections: VIS_SECTIONS,
  icon: <Icon.Visualizations />,
  tabTitle: "Create visualization",
  text: "Create visualization",
  searchPlaceholder: "Search visualizations",
});

export const TABS: Panel.Tabs = {
  [Base.TAB_TYPE]: Selector,
  [Base.VISUALIZATION_TAB_TYPE]: VisualizationSelector,
};
