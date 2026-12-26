// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { canvas, latestSample, value } from "@synnaxlabs/pluto/ether";
import type { PropsWithChildren, ReactElement } from "react";

import { Overview } from "@/feature/channel/overview";
import { type RenderedResourceTab, renderResourceTab } from "@/platform/panel/testutil";
import { Task } from "@/platform/task";
import { createRegistry } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";

const client = createTestClient();

const TAB = Overview.TABS[channel.TYPE_RESOURCE_ID.type];

const TASK_REGISTRY = createRegistry();

/** The parts that draw the newest value of the channel. */
const AETHER_REGISTRY = {
  ...canvas.REGISTRY,
  ...latestSample.REGISTRY,
  ...value.REGISTRY,
};

export interface RenderOverviewOptions {
  /** The client that the page uses. */
  as?: Client;
  /** The tree items that name and open each type of record. */
  items?: Tree.Items;
}

/** Renders the tab of the page of the channel. */
export const renderOverview = async (
  key: channel.Key,
  { as = client, items = {} }: RenderOverviewOptions = {},
): Promise<RenderedResourceTab> => {
  const Provider = ({ children }: PropsWithChildren): ReactElement => (
    <Task.RegistryProvider registry={TASK_REGISTRY}>
      <Tree.Provider items={items}>{children}</Tree.Provider>
    </Task.RegistryProvider>
  );
  return await renderResourceTab({
    owner: client,
    client: as,
    tab: TAB,
    resource: channel.resourceID(key),
    provider: Provider,
    additionalRegistry: AETHER_REGISTRY,
    telemetry: true,
  });
};

/**
 * Loads the module of the lazy page. Await it at the top level of a spec file, so the
 * cold load runs while the file imports, which no timeout bounds.
 */
export const preloadOverview = (): Promise<void> => TAB.Content.preload();
