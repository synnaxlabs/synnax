// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type project, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Code } from "@synnaxlabs/pluto";
import { canvas, latestSample, readout } from "@synnaxlabs/pluto/ether";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";

import { Overview } from "@/feature/channel/overview";
import { Device } from "@/feature/device";
import { type RenderedResourceTab, renderResourceTab } from "@/platform/panel/testutil";
import { Task } from "@/platform/task";
import { createRegistry } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import { getBySelector, MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

const TAB = Overview.TABS[channel.TYPE_RESOURCE_ID.type];

const TASK_REGISTRY = createRegistry({
  integrations: [
    {
      prefix: "labjack",
      name: "LabJack",
      icon: <Icon.Logo.LabJack />,
      selectables: [],
    },
  ],
});

/** The parts that draw the newest value of the channel. */
const AETHER_REGISTRY = {
  ...canvas.REGISTRY,
  ...latestSample.REGISTRY,
  ...readout.REGISTRY,
};

export interface RenderOverviewOptions {
  /** The client that the page uses. */
  as?: Synnax;
  /** The tree items that name and open each type of record. */
  items?: Tree.Items;
  /**
   * The languages of the code editors. Monaco registers them only when it first starts
   * on a page, so each render of a spec file passes the same ones.
   */
  languages?: Code.ProviderProps["languages"];
  /** The project of the channel, if it has one. */
  project?: project.Key;
  /** The pixels across the tab. The box that holds it does not follow the page. */
  width?: number;
}

/** Renders the tab of the page of the channel. */
export const renderOverview = async (
  key: channel.Key,
  { as = client, items = {}, languages, project, width }: RenderOverviewOptions = {},
): Promise<RenderedResourceTab> => {
  const Provider = ({ children }: PropsWithChildren): ReactElement => {
    const page =
      width == null ? (
        children
      ) : (
        <div style={{ display: "flex", flexDirection: "column", flex: 1, width }}>
          {children}
        </div>
      );
    return (
      <Task.RegistryProvider registry={TASK_REGISTRY}>
        <Device.ChangeSourceProvider>
          <Tree.Provider items={items}>
            {languages == null ? (
              page
            ) : (
              <Code.Provider languages={languages}>{page}</Code.Provider>
            )}
          </Tree.Provider>
        </Device.ChangeSourceProvider>
      </Task.RegistryProvider>
    );
  };
  return await renderResourceTab({
    owner: client,
    client: as,
    tab: TAB,
    resource: channel.resourceID(key),
    project,
    provider: Provider,
    additionalRegistry: AETHER_REGISTRY,
    telemetry: true,
  });
};

/**
 * Presses the pencil of the calculation, and resolves once its editor has the focus.
 * The editor takes it a frame after it mounts, which closes a picker opened before.
 */
export const startCalculationEdit = async (): Promise<void> => {
  const pencil = await screen.findByRole("button", { name: "Edit calculation" });
  await act(async () => fireEvent.click(pencil));
  await waitFor(() => getBySelector(document, ".monaco-editor.focused"), {
    timeout: MONACO_TIMEOUT,
  });
};

/**
 * Loads the module of the lazy page. Await it at the top level of a spec file, so the
 * cold load runs while the file imports, which no timeout bounds.
 */
export const preloadOverview = (): Promise<void> => TAB.Content.preload();
