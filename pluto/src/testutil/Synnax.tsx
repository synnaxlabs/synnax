// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection, Synnax as Client } from "@synnaxlabs/client";
import { disableActEnvironment } from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";
import {
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  Suspense,
} from "react";

import { Aether } from "@/aether";
import type { aether } from "@/aether/aether";
import { Alamos } from "@/alamos";
import { alamos } from "@/alamos/aether";
import { color as aetherColor } from "@/color/aether";
import { Custom } from "@/schematic/node/common/custom";
import { Placement } from "@/schematic/placement";
import { Status } from "@/status";
import { status } from "@/status/aether";
import { Synnax } from "@/synnax";
import { synnax } from "@/synnax/aether";
import { Telem } from "@/telem";
import { telem } from "@/telem/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { createAetherProvider } from "@/testutil/Aether";
import { theming } from "@/theming/aether";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { canvasTest } from "@/vis/render/testutil";
import { Staleness } from "@/vis/staleness";
import { staleness } from "@/vis/staleness/aether";

interface RenderContextSeedProps extends PropsWithChildren {
  context: canvasTest.Recorder;
}

const RenderContextSeed = ({
  context,
  children,
}: RenderContextSeedProps): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: canvasTest.RenderProvider.TYPE,
    schema: canvasTest.RenderProvider.stateZ,
    initialState: { context },
  });
  // Canvas pixels start at the top left of the document body.
  const body: RefObject<HTMLElement | null> = { current: document.body };
  return (
    <Aether.Composite path={path}>
      <Canvas.Pointer container={body}>{children}</Canvas.Pointer>
    </Aether.Composite>
  );
};

/** Tests assert on reported statuses, so their printed copies are noise. */
const quiet = (): void => {};

const TEST_THEME = theme.themeZ.parse(theme.SYNNAX_THEMES.synnaxLight);

// Mounts the production Aether theming provider without the React provider's
// font loading, which jsdom cannot perform (no FontFace).
const ThemingSeed = ({ children }: PropsWithChildren): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: theming.Provider.TYPE,
    schema: theming.Provider.z,
    initialState: { theme: TEST_THEME, fontURLs: [] },
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

const SERIES_COLORS = ["#dc136c", "#20a4f3", "#52ffb8"].map((c) => color.construct(c));

// Fixed series colors, so a spec never depends on the colors stored in the Core.
const FixedSeries = ({ children }: PropsWithChildren): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: aetherColor.SeriesProvider.TYPE,
    schema: aetherColor.SeriesProvider.z,
    initialState: { colors: SERIES_COLORS },
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

export interface CreateSynnaxWrapperParams {
  client: Client | null;
  /** Extra Aether components merged into the test render registry. */
  additionalRegistry?: aether.ComponentRegistry;
  /**
   * Seeds the given fake render context into the Aether tree, so canvas-rendered
   * components can mount and record draw calls without a real canvas. Construct one
   * with {@link canvasTest.record} and keep the reference for assertions.
   */
  renderContext?: canvasTest.Recorder;
  /**
   * When defined, mounts the telemetry provider stack so components that resolve
   * telem sources (e.g. value cells) can mount. The factories are added to the
   * production factory set; pass `[new telemTest.TestFactory()]` to resolve
   * telemTest source and sink specs.
   */
  telemFactories?: telem.Factory[];
  /** Mounts a controller around the children. Each part that sends commands needs one. */
  controlled?: boolean;
  /** Connection status the Synnax context reports; defaults to disconnected. */
  connectionStatus?: connection.Status;
  /** Called with the root of the worker tree, to read component state in a spec. */
  onRoot?: (root: aether.Root) => void;
  /** Prints each error that an error handler reports. Defaults to printing nothing. */
  log?: Status.AggregatorProps["log"];
}

export const createSynnaxWrapper = ({
  client,
  additionalRegistry,
  renderContext,
  telemFactories,
  controlled = false,
  connectionStatus,
  onRoot,
  log = quiet,
}: CreateSynnaxWrapperParams): FC<PropsWithChildren> => {
  if (client != null) disableActEnvironment();
  const AetherProvider = createAetherProvider(
    {
      ...synnax.REGISTRY,
      ...status.REGISTRY,
      ...alamos.REGISTRY,
      ...theming.REGISTRY,
      ...aetherColor.REGISTRY,
      ...staleness.REGISTRY,
      ...(renderContext != null
        ? {
            [canvasTest.RenderProvider.TYPE]: canvasTest.RenderProvider,
            [canvas.Pointer.TYPE]: canvas.Pointer,
          }
        : {}),
      ...(telemFactories != null
        ? {
            [telem.PROVIDER_TYPE]: telem.createProvider((c) =>
              telem.createFactory(c, telemFactories),
            ),
          }
        : {}),
      ...(controlled ? control.REGISTRY : {}),
      ...additionalRegistry,
    },
    onRoot,
  );
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => {
    let inner =
      renderContext == null ? (
        children
      ) : (
        <RenderContextSeed context={renderContext}>{children}</RenderContextSeed>
      );
    if (controlled)
      inner = (
        <Control.Controller name="View" authority={1}>
          {inner}
        </Control.Controller>
      );
    inner = <Staleness.Provider>{inner}</Staleness.Provider>;
    inner = <Placement.Provider>{inner}</Placement.Provider>;
    if (telemFactories != null) inner = <Telem.Provider>{inner}</Telem.Provider>;
    // As in Pluto's provider, motion wraps everything, so a drawing that moves draws.
    return (
      <Custom.MotionProvider>
        <AetherProvider>
          <Status.Aggregator log={log}>
            <Alamos.Provider level="warn">
              <Synnax.TestProvider client={client} status={connectionStatus}>
                <Suspense fallback={null}>
                  <ThemingSeed>
                    <FixedSeries>{inner}</FixedSeries>
                  </ThemingSeed>
                </Suspense>
              </Synnax.TestProvider>
            </Alamos.Provider>
          </Status.Aggregator>
        </AetherProvider>
      </Custom.MotionProvider>
    );
  };
  return Wrapper;
};

export const createAsyncSynnaxWrapper = async (
  params: CreateSynnaxWrapperParams,
): Promise<FC<PropsWithChildren>> => {
  const { client } = params;
  if (client != null) await client.connect();
  return createSynnaxWrapper(params);
};
