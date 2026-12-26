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

const playbackZ = z.object({
  recorded: z.boolean().default(false),
  live: z.boolean().default(true),
  playing: z.boolean().default(true),
  speed: z.number().default(1),
  time: z.string().default(""),
  gap: z.boolean().default(false),
  age: z.string().default(""),
});
const stateZ = z.looseObject({ playback: playbackZ.default(playbackZ.parse({})) });

const actionZ = z.function({ input: z.tuple([]), output: z.void() });
const numberActionZ = z.function({ input: z.tuple([z.number()]), output: z.void() });
const methodsZ = {
  pause: actionZ,
  play: actionZ,
  live: actionZ,
  step: numberActionZ,
  setSpeed: numberActionZ,
};

// The real worker needs a canvas and a camera. This one moves its state alone, and the
// view shows its empty content.
class WorkerStub
  extends aether.Leaf<typeof stateZ, object, typeof methodsZ>
  implements aether.HandlersFromSchema<typeof methodsZ>
{
  static readonly TYPE = "video";
  static readonly METHODS = methodsZ;
  override schema = stateZ;
  override methods = methodsZ;

  pause(): void {
    this.set({ live: false, playing: false });
  }

  play(): void {
    if (this.state.playback.recorded) this.set({ playing: true });
    else this.live();
  }

  live(): void {
    this.set({ live: true, playing: true });
  }

  step(): void {
    this.pause();
  }

  setSpeed(speed: number): void {
    this.set({ speed });
  }

  protected set(playback: Partial<z.infer<typeof playbackZ>>): void {
    this.setState((s) => ({ ...s, playback: { ...s.playback, ...playback } }));
  }
}

// Says that a picture shows, as the real worker does once it draws one.
class LiveWorkerStub extends WorkerStub {
  override afterUpdate(): void {
    if (this.state.empty !== false) this.setState((s) => ({ ...s, empty: false }));
  }
}

// Says that the channel holds video.
class RecordedWorkerStub extends LiveWorkerStub {
  override afterUpdate(): void {
    super.afterUpdate();
    if (!this.state.playback.recorded) this.set({ recorded: true });
  }
}

// Pauses at a time with no recording.
class GapWorkerStub extends RecordedWorkerStub {
  override pause(): void {
    this.set({
      live: false,
      playing: false,
      time: "Dec 24 18:33:34.003",
      gap: true,
      age: "10s",
    });
  }
}

const WORKERS = {
  empty: WorkerStub,
  live: LiveWorkerStub,
  recorded: RecordedWorkerStub,
  gap: GapWorkerStub,
};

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
  /** What the channel of the view gives it. Defaults to empty. */
  worker?: keyof typeof WORKERS;
  /** The width of the tab. Defaults to the width of the window. */
  width?: number;
}

/** Creates a video view on the Core and mounts the component in a tab that holds it. */
export const renderVideo = async (
  Component: ComponentType,
  {
    video: overrides,
    as = client,
    bindings,
    worker = "empty",
    width,
  }: RenderVideoOptions = {},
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
      [WorkerStub.TYPE]: WORKERS[worker],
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
          <div style={{ width: width ?? "100%", height: "100%" }}>
            <Content />
          </div>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key, store };
};
