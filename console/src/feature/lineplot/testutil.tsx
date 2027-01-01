// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type connection,
  DataType,
  lineplot,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { Component } from "@synnaxlabs/lyra/component";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Channel, LinePlot, Panel, Synnax } from "@synnaxlabs/pluto";
import { aether, lineplot as pLineplot } from "@synnaxlabs/pluto/ether";
import { type bounds, box, deep, id, TimeStamp, xy } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import {
  type ComponentType,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  Suspense,
} from "react";
import { vi } from "vitest";
import * as z from "zod";

import { COMMANDS } from "@/feature/lineplot/commands";
import { TABS } from "@/feature/lineplot/external";
import { Command } from "@/platform/command";
import { Modals } from "@/platform/modals";
import { createResourceTab, focusTab, primePanel } from "@/platform/panel/testutil";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { Session } from "@/session";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  getBySelector,
} from "@/testutil";

export const client = createTestClient();

const BINDINGS = Command.createBindings(COMMANDS);

const stubStateZ = z.looseObject({});

const compositeStub = (type: string): aether.ComponentConstructor =>
  class extends aether.Composite<typeof stubStateZ> {
    static readonly TYPE = type;
    override schema = stubStateZ;
  };

const leafStub = (type: string): aether.ComponentConstructor =>
  class extends aether.Leaf<typeof stubStateZ> {
    static readonly TYPE = type;
    override schema = stubStateZ;
  };

/** What the stubbed workers of a plot answer in place of a drawn canvas. */
export interface WorkerAnswers {
  /** The values of x1 that the plot reads for each span of the home view. */
  x1Bounds?: bounds.Bounds;
  /** Gives the view to store for a viewport. Defaults to its positions. */
  getPersistedView?: (
    viewport: box.Box,
  ) => pLineplot.PersistedView | Promise<pLineplot.PersistedView>;
  /** What the plot gives for a break action. With it, the plot has a closed break. */
  breakChange?: pLineplot.BreaksChange;
  /** What the plot drew under the last press. Defaults to nothing. */
  pick?: () => pLineplot.Picked | null | Promise<pLineplot.Picked | null>;
  /** The range that the strip of x1 reads as under the pointer. */
  hoveredRange?: Omit<LinePlot.Range.MenuProps, "zoomed" | "onZoom">;
  /** What the channel of each line lost, as the sweep of a drawn plot finds it. */
  loss?: "stale";
}

const plotMethodsZ = {
  getXBounds: pLineplot.linePlotMethodsZ.getXBounds,
  getPersistedView: pLineplot.linePlotMethodsZ.getPersistedView,
  getBreakChange: pLineplot.linePlotMethodsZ.getBreakChange,
  getSeams: pLineplot.linePlotMethodsZ.getSeams,
  pick: pLineplot.linePlotMethodsZ.pick,
};

// linePlotStub stubs the worker of a plot.
const linePlotStub = ({
  x1Bounds,
  getPersistedView = (viewport) => ({
    variant: "position",
    x: box.xBounds(viewport),
    y: box.yBounds(viewport),
  }),
  breakChange,
  pick = () => null,
}: WorkerAnswers = {}): aether.ComponentConstructor =>
  class
    extends aether.Composite<
      typeof stubStateZ,
      {},
      aether.Component,
      typeof plotMethodsZ
    >
    implements aether.HandlersFromSchema<typeof plotMethodsZ>
  {
    static readonly TYPE = "LinePlot";
    override schema = stubStateZ;
    override methods = plotMethodsZ;
    override afterUpdate(): void {
      const breaks = { open: 0, closed: 1 };
      if (breakChange != null && !deep.equal(this.state.breaks, breaks))
        this.setState((s) => ({ ...s, breaks }));
    }
    getXBounds(): Record<string, bounds.Bounds> {
      return x1Bounds == null ? {} : { x1: x1Bounds };
    }
    async getPersistedView(viewport: box.Box): Promise<pLineplot.PersistedView> {
      return await getPersistedView(viewport);
    }
    getBreakChange(): pLineplot.BreaksChange | null {
      return breakChange ?? null;
    }
    getSeams(): number[] {
      return [];
    }
    async pick(): Promise<pLineplot.Picked | null> {
      return await pick();
    }
  };

/**
 * Stubs the Aether workers of a plot, which draw on a canvas that a spec has no GPU
 * for, so the whole plot renders.
 */
export const STUB_REGISTRY: aether.ComponentRegistry = {
  LinePlot: linePlotStub(),
  XAxis: compositeStub("XAxis"),
  YAxis: compositeStub("YAxis"),
  line: leafStub("line"),
  Rule: leafStub("Rule"),
  tooltip: leafStub("tooltip"),
  measure: leafStub("measure"),
  "range-provider": leafStub("range-provider"),
  ...POINTER_REGISTRY,
};

/**
 * Stubs the Aether workers of a plot as STUB_REGISTRY does, with workers that give
 * answers. A spec has no canvas to lay out the axes or to hit test the pointer, so a
 * menu that reads the time of a selection, or the range under the pointer, reads these.
 */
export const createStubRegistry = ({
  hoveredRange,
  loss,
  ...plot
}: WorkerAnswers): aether.ComponentRegistry => ({
  ...STUB_REGISTRY,
  LinePlot: linePlotStub(plot),
  line: class extends aether.Leaf<typeof stubStateZ> {
    static readonly TYPE = "line";
    override schema = stubStateZ;
    override afterUpdate(): void {
      const lost = { x: null, y: loss };
      if (loss != null && !deep.equal(this.state.lost, lost))
        this.setState((s) => ({ ...s, lost }));
    }
  },
  "range-provider": class extends aether.Leaf<typeof stubStateZ> {
    static readonly TYPE = "range-provider";
    override schema = stubStateZ;
    override afterUpdate(): void {
      if (hoveredRange != null && this.state.hovered == null)
        this.setState((s) => ({ ...s, hovered: hoveredRange }));
    }
  },
});

let projectKey: string | undefined;
export const project = async (): Promise<string> =>
  (projectKey ??= (await client.projects.create({ name: id.create() })).key);

// loadLinePlot primes key's Flux cache through the production retrieve path. The
// single-hook bootstrap keeps the suspending useEnsure from being followed by
// other hooks, a shape that trips a React 19 concurrent-replay error.
const loadLinePlot = async (
  Wrapper: FC<PropsWithChildren>,
  key: string,
): Promise<void> => {
  const Bootstrap = (): ReactElement => {
    LinePlot.useEnsure({ key });
    return <div data-testid="loaded" />;
  };
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(
      <Suspense fallback={null}>
        <Bootstrap />
      </Suspense>,
      { wrapper: Wrapper },
    );
  });
  await within(utils.container).findByTestId("loaded");
};

export const createPreloadedState = (
  key: string,
  plotState: Partial<Session.LinePlot.State> = {},
): ConsolePreloadedState => ({
  [Session.LinePlot.SLICE_NAME]: {
    ...Session.LinePlot.ZERO_SLICE_STATE,
    windows: {
      [MAIN_WINDOW]: { [key]: { ...Session.LinePlot.ZERO_STATE, ...plotState } },
    },
  },
});

export interface RenderLinePlotOptions {
  linePlot?: Partial<lineplot.New>;
  preloadedState?: (key: string) => ConsolePreloadedState;
  /** The client the component renders against; defaults to the root client. */
  as?: Client;
  /** Extra Aether components, for a component that needs the worker. */
  additionalRegistry?: aether.ComponentRegistry;
  /** The fixed time the component reads as now; defaults to the real clock. */
  now?: TimeStamp;
  /** Selects the panel and its tab, so the plot shows. */
  visible?: boolean;
  /** The connection status that the component sees. Defaults to disconnected. */
  connectionStatus?: connection.Status;
}

const { Content } = TABS[lineplot.TYPE_RESOURCE_ID.type];

/** The tab content of a plot, in a pointer scope on the page. */
export const ContentInPointer = inPointer(Content);

const ChannelMenuStub = ({
  keys,
  primaryMenuItems,
  onDownload,
}: Channel.MenuProps): ReactElement => {
  const { data = [] } = Channel.useResultMultiple({ where: { key: { in: keys } } });
  return (
    <Menu.Menu>
      {primaryMenuItems}
      <Menu.Item itemKey="channel">{`Menu of channel ${keys.join()}`}</Menu.Item>
      {data.length > 0 && (
        <Menu.Item
          itemKey="download"
          onClick={() => onDownload?.({ channels: keys, name: data[0].name })}
        >
          Download data
        </Menu.Item>
      )}
    </Menu.Menu>
  );
};

const channelMenu = Component.renderProp(ChannelMenuStub);

/** Puts a stub of the channel menu above the component. */
export const withChannelMenu = (Wrapped: ComponentType): ComponentType => {
  const WithChannelMenu = () => (
    <Channel.MenuProvider value={channelMenu}>
      <Wrapped />
    </Channel.MenuProvider>
  );
  return WithChannelMenu;
};

/** Creates a channel that nothing writes to, with a unit. */
export const createChannelIn = async (unit: string): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("pressure"),
    dataType: DataType.FLOAT32,
    virtual: true,
    unit,
  });

/** Opens the context menu of the plot that renderLinePlot rendered, at a point. */
export const openPlotMenu = (at: xy.XY = xy.ZERO): void => {
  fireEvent.contextMenu(getBySelector(document.body, ".pluto-line-plot"), {
    clientX: at.x,
    clientY: at.y,
  });
};

/** Opens the context menu of the range strip of the plot that renderLinePlot drew. */
export const openRangeStripMenu = (): void => {
  fireEvent.contextMenu(getBySelector(document.body, ".pluto-lineplot-range-provider"));
};

/** Opens the picker of the first color swatch in container and picks a named color. */
export const pickNamedColor = async (
  container: HTMLElement,
  name: string,
): Promise<void> => {
  const swatch = container.querySelector<HTMLElement>(".lyra-color-swatch");
  if (swatch == null) throw new Error("no color swatch rendered");
  fireEvent.click(swatch);
  fireEvent.click(await screen.findByRole("button", { name }));
};

/**
 * Drags a selection with Alt held across the viewport of the plot in container. A drag
 * sends its moves once per frame, so the frames run on fake timers.
 */
export const dragSelect = (container: HTMLElement, from: xy.XY, to: xy.XY): void => {
  const mask = container.querySelector<HTMLElement>(".pluto-viewport-mask__container");
  if (mask == null) throw new Error("no viewport rendered");
  const pointer = (at: xy.XY, button: number) => ({
    pointerId: 1,
    isPrimary: true,
    button,
    altKey: true,
    clientX: at.x,
    clientY: at.y,
  });
  vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
  try {
    fireEvent.pointerDown(mask, pointer(from, 0));
    fireEvent.pointerMove(mask, pointer(to, -1));
    act(() => {
      vi.advanceTimersToNextFrame();
    });
    fireEvent.pointerUp(mask, pointer(to, 0));
  } finally {
    vi.useRealTimers();
  }
};

/**
 * Creates a line plot on the Core, and a Console wrapper with the plot loaded into the
 * Flux cache.
 */
export const createLinePlotWrapper = async ({
  linePlot: overrides,
  preloadedState,
  as = client,
  additionalRegistry,
}: RenderLinePlotOptions = {}) => {
  const created = await client.linePlots.create({
    project: await project(),
    name: uniqueName("Test Plot"),
    ...overrides,
  });
  const { wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: preloadedState?.(created.key),
    additionalRegistry,
    bindings: BINDINGS,
  });
  await loadLinePlot(wrapper, created.key);
  return { key: created.key, project: created.project, wrapper, store };
};

// renderLinePlot creates a line plot on the server, mounts Component inside the panel
// and tab scopes of a seeded resource tab (the way the mosaic renders a tab) with the
// plot loaded into the Flux cache and a live Modals.Stack, and returns the render
// result plus the Redux store and plot key.
export const renderLinePlot = async (
  Component: ComponentType,
  options: RenderLinePlotOptions = {},
) => {
  const {
    key,
    project: projectKey,
    wrapper: Wrapper,
    store,
  } = await createLinePlotWrapper(options);
  const { now, visible = false, as = client, connectionStatus } = options;
  const clock = () => now ?? TimeStamp.now();
  const { panelKey, tabKey } = await createResourceTab(
    client,
    lineplot.resourceID(key),
    projectKey,
  );
  await primePanel(Wrapper, panelKey);
  if (visible) focusTab(store, panelKey, tabKey);
  const Shown = (): ReactElement =>
    connectionStatus == null ? (
      <Component />
    ) : (
      <Synnax.TestProvider client={as} status={connectionStatus}>
        <Component />
      </Synnax.TestProvider>
    );
  // React counts a `use` read as a suspend even when it is cached. A sync act leaves
  // the work it queues unflushed.
  let result!: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <Panel.Scope.Provider value={panelKey}>
        <Panel.TabScope.Provider value={tabKey}>
          <ClockProvider value={clock}>
            <Shown />
          </ClockProvider>
          <Modals.Stack />
        </Panel.TabScope.Provider>
      </Panel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key, result, store };
};
