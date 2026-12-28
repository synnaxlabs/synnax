// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log as clientLog, type log, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Log, Panel as PlutoPanel } from "@synnaxlabs/pluto";
import type { aether } from "@synnaxlabs/pluto/ether";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render } from "@testing-library/react";
import type { ComponentType } from "react";

import { createResourceTab, primePanel } from "@/platform/panel/testutil";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  renderEnsured,
} from "@/testutil";

export const client = createTestClient();

let projectKey: string | undefined;
const project = async (): Promise<string> =>
  (projectKey ??= (await client.projects.create({ name: id.create() })).key);

export interface RenderLogOptions {
  log?: Partial<log.New>;
  preloadedState?: (key: string) => ConsolePreloadedState;
  /** The client the component renders against; defaults to the root client. */
  as?: Client;
  /** Extra Aether components, for a component that needs the worker. */
  additionalRegistry?: aether.ComponentRegistry;
}

// renderLog creates a log on the server and mounts Component in a seeded resource tab,
// as the mosaic does. It returns the render result, the Redux store, and the log key.
export const renderLog = async (
  Component: ComponentType,
  {
    log: logOverrides,
    preloadedState,
    as = client,
    additionalRegistry,
  }: RenderLogOptions = {},
) => {
  const created = await client.logs.create({
    project: await project(),
    name: uniqueName("Test Log"),
    ...logOverrides,
  });
  const { wrapper: Wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: preloadedState?.(created.key),
    additionalRegistry,
  });
  await renderEnsured(Wrapper, Log.useEnsure, { key: created.key });
  const { panelKey, tabKey } = await createResourceTab(
    client,
    clientLog.resourceID(created.key),
    created.project,
  );
  await primePanel(Wrapper, panelKey);
  // The toolbar suspends on channel fetches; a tree that suspends inside a sync
  // act never commits, so the mount needs an async act (see renderHookSuspended).
  let result!: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <Log.Scope.Provider value={created.key}>
            <Component />
          </Log.Scope.Provider>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key: created.key, result, store };
};
