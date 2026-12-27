// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";

import { Range } from "@/feature/range";
import { type RenderedResourceTab, renderResourceTab } from "@/platform/panel/testutil";
import { HaulProvider } from "@/testutil";

const client = createTestClient();

const TAB = Range.Overview.TABS[ranger.TYPE_RESOURCE_ID.type];

export interface RenderOverviewResult extends Omit<
  RenderedResourceTab,
  "setTabResource"
> {
  /** Points the tab of the overview at the range. */
  setTabResource: (rangeKey: ranger.Key) => Promise<void>;
}

export interface RenderOverviewOptions {
  /** The width of the pane that holds the overview, as CSS. */
  width?: string;
}

/** Renders the overview of the range in a tab, as the client `as` sees it. */
export const renderOverview = async (
  rangeKey: ranger.Key,
  as: Client = client,
  { width }: RenderOverviewOptions = {},
): Promise<RenderOverviewResult> => {
  const { setTabResource, ...rest } = await renderResourceTab({
    owner: client,
    client: as,
    tab: TAB,
    resource: ranger.resourceID(rangeKey),
    width,
    provider: HaulProvider,
  });
  return {
    ...rest,
    setTabResource: async (next) => await setTabResource(ranger.resourceID(next)),
  };
};

/**
 * Loads the module of the lazy overview. Await it at the top level of a spec file, so
 * the cold load runs while the file imports, which no timeout bounds.
 */
export const preloadOverview = (): Promise<void> => TAB.Content.preload();
