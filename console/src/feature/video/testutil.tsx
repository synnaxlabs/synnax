// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax as Client, video } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Panel as PlutoPanel, Video } from "@synnaxlabs/pluto";
import { aether } from "@synnaxlabs/pluto/ether";
import { DataType } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render } from "@testing-library/react";
import type { ComponentType } from "react";
import * as z from "zod";

import { createResourceTab, primePanel } from "@/platform/panel/testutil";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { createConsoleWrapper, renderEnsured } from "@/testutil";

export const client = createTestClient();

const stateZ = z.looseObject({});

// The real worker needs a canvas. The view shows its empty content without one.
class WorkerStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "video";
  override schema = stateZ;
}

// Says that a picture shows, as the real worker does once it draws one.
class LiveWorkerStub extends WorkerStub {
  override afterUpdate(): void {
    if (this.state.empty !== false) this.setState((s) => ({ ...s, empty: false }));
  }
}

/** Creates a channel that holds the video of a camera. */
export const createCameraChannel = async () =>
  await client.channels.create({
    name: uniqueName("camera"),
    dataType: DataType.VIDEO,
    virtual: true,
  });

export interface RenderVideoOptions {
  video?: Partial<video.New>;
  /** The client the component renders against; defaults to the root client. */
  as?: Client;
  /** The keys of each command. Defaults to none. */
  bindings?: Record<string, string[]>;
  /** Whether the view shows a picture. Defaults to false. */
  live?: boolean;
}

/** Creates a video view on the Core and mounts the component in a tab that holds it. */
export const renderVideo = async (
  Component: ComponentType,
  { video: overrides, as = client, bindings, live = false }: RenderVideoOptions = {},
) => {
  const project = await client.projects.create({ name: uniqueName("project") });
  const { key } = await client.videos.create({
    project: project.key,
    name: "Pad camera",
    ...overrides,
  });
  const { wrapper: Wrapper, store } = await createConsoleWrapper({
    client: as,
    additionalRegistry: {
      [WorkerStub.TYPE]: live ? LiveWorkerStub : WorkerStub,
      ...POINTER_REGISTRY,
    },
    bindings,
  });
  await renderEnsured(Wrapper, Video.useEnsure, { key });
  const { panelKey, tabKey } = await createResourceTab(client, video.resourceID(key));
  await primePanel(Wrapper, panelKey);
  const Content = inPointer(Component);
  // The toolbar suspends on channel fetches; a tree that suspends inside a sync act
  // never commits, so the mount needs an async act.
  await act(async () => {
    render(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <Content />
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key, store };
};
