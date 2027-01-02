// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  DataType,
  framer,
  group,
  label,
  lineplot,
  NotFoundError,
  panel,
  project,
  ranger,
  type Synnax as Client,
  TooLargeError,
  user,
} from "@synnaxlabs/client";
import {
  type BuiltinRole,
  createPanelProject,
  createTestClient,
  createTestClientWithPolicy,
  RoleClients,
  type TestPolicy,
} from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight, withMotionAsync } from "@synnaxlabs/lyra/styletest";
import { Text } from "@synnaxlabs/lyra/text";
import {
  Access,
  Channel,
  LinePlot as PLinePlot,
  Panel as PPanel,
  Synnax,
} from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useEffect } from "react";
import { beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Panel } from "@/feature/panel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import {
  createJSONFile,
  fakeFileEntry,
  FileDragSource,
  fireFileDrop,
  startFileDrag,
} from "@/platform/fs/testutil";
import { LinePlot } from "@/platform/lineplot";
import { Panel as PlatformPanel } from "@/platform/panel";
import { createServerPanel } from "@/platform/panel/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  type CaptureStatusesProps,
  type ConsolePreloadedState,
  createConsoleWrapper,
  getBySelector,
  type TestStore,
  withSelectedProject,
} from "@/testutil";

// The shape a reload hydrates: the persisted selection with the keep-alive set
// cleared, since it is excluded from persistence.
const hydrated = (key: panel.Key): ConsolePreloadedState => ({
  [Session.Panel.SLICE_NAME]: {
    ...Session.Panel.ZERO_SLICE_STATE,
    windows: {
      [Drift.MAIN_WINDOW]: { ...Session.Panel.ZERO_WINDOW_STATE, selected: key },
    },
  },
});

const client = createTestClient();
const roles = new RoleClients(client);

const mounts: panel.Key[] = [];
const unmounts: panel.Key[] = [];

const ProbeContent: PlatformPanel.Content = () => {
  const panelKey = PPanel.useKey();
  useEffect(() => {
    mounts.push(panelKey);
    return () => void unmounts.push(panelKey);
  }, [panelKey]);
  return <Text.Text>{`content-${panelKey}`}</Text.Text>;
};

const ProbeName: PlatformPanel.TabName = () => <Text.Text>probe</Text.Text>;

const ProbeIcon: PlatformPanel.TabIcon = () => <Icon.Visualize />;

const tabMounts: panel.TabKey[] = [];
const tabUnmounts: panel.TabKey[] = [];

// The panel-keyed probe can't tell tabs in the same panel apart, so overlay
// tests use a tab-keyed variant.
const TabProbeContent: PlatformPanel.Content = () => {
  const tabKey = PPanel.useTabKey();
  useEffect(() => {
    tabMounts.push(tabKey);
    return () => void tabUnmounts.push(tabKey);
  }, [tabKey]);
  return <Text.Text>{`tab-content-${tabKey}`}</Text.Text>;
};

const PROBE_COMMAND = "probe";
const BINDINGS = { [PROBE_COMMAND]: ["F8"] };
const commandRuns: panel.TabKey[] = [];

// Records every key this tab's content actually runs, so a test can assert which tabs
// the mosaic lets hear a keystroke.
const KeyProbeContent: PlatformPanel.Content = () => {
  const tabKey = PPanel.useTabKey();
  return (
    <>
      <Shortcut.Handler
        command={PROBE_COMMAND}
        onRun={() => commandRuns.push(tabKey)}
      />
      <Text.Text>{`tab-content-${tabKey}`}</Text.Text>
    </>
  );
};

const cancelRuns: panel.TabKey[] = [];

// Has a use for Escape from the moment it mounts, as a selection on a plot does.
const CancelProbeContent: PlatformPanel.Content = () => {
  const tabKey = PPanel.useTabKey();
  return (
    <>
      <Shortcut.Handler
        command={Shortcut.CANCEL_COMMAND}
        onRun={() => cancelRuns.push(tabKey)}
      />
      <Text.Text>{`tab-content-${tabKey}`}</Text.Text>
    </>
  );
};

const MissingName: PlatformPanel.TabName = () => {
  throw new NotFoundError("missing");
};

const channelDrops: channel.Key[][] = [];

// Takes a channel drop over its whole area, as a plot does.
const ChannelProbeContent: PlatformPanel.Content = () => {
  const dropProps = Haul.useDropTarget({
    type: "channel-probe",
    canDrop: Channel.canDropHaulItem,
    onDrop: ({ items }) => {
      const dropped = Channel.filterHaulItems(items);
      channelDrops.push(dropped.map(({ key }) => key));
      return dropped;
    },
  });
  return (
    <div style={{ width: "100%", height: "100%" }} {...dropProps}>
      channel probe
    </div>
  );
};

const REGISTRY: PlatformPanel.Tabs = {
  missingProbe: {
    title: "Probe",
    Content: ProbeContent,
    Name: MissingName,
    Icon: ProbeIcon,
  },
  [lineplot.TYPE_RESOURCE_ID.type]: {
    title: "Line plot",
    Content: ProbeContent,
    Name: ProbeName,
    Icon: ProbeIcon,
    Guard: PlatformPanel.createGuard(PLinePlot),
    restore: async () => {
      throw new TooLargeError("the request to http://core has 5349087 bytes");
    },
  },
  probe: { title: "Probe", Content: ProbeContent, Name: ProbeName, Icon: ProbeIcon },
  channelProbe: {
    title: "Probe",
    Content: ChannelProbeContent,
    Name: ProbeName,
    Icon: ProbeIcon,
  },
  tabProbe: {
    title: "Probe",
    Content: TabProbeContent,
    Name: ProbeName,
    Icon: ProbeIcon,
  },
  keyProbe: {
    title: "Probe",
    Content: KeyProbeContent,
    Name: ProbeName,
    Icon: ProbeIcon,
  },
  cancelProbe: {
    title: "Probe",
    Content: CancelProbeContent,
    Name: ProbeName,
    Icon: ProbeIcon,
  },
};

const noopFileDrop = vi.fn();

const createTab = (): panel.NewTab => ({
  variant: "view",
  key: uuid.create(),
  type: "probe",
});

const probePanel = async (): Promise<panel.Panel> =>
  await createServerPanel(client, {
    variant: "leaf",
    tabs: [{ variant: "view", key: uuid.create(), type: "probe" }],
  });

const setup = async (
  preloadedState?: ConsolePreloadedState,
  as: Client = client,
): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  const { wrapper: Console, store } = await createConsoleWrapper({
    client: as,
    preloadedState,
    bindings: BINDINGS,
  });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <PlatformPanel.RendererContext value={REGISTRY}>
        {children}
      </PlatformPanel.RendererContext>
    </Console>
  );
  return { wrapper, store };
};

const overlay = (
  store: TestStore,
  key: panel.Key,
  tabKey: panel.TabKey,
  otherTabKeys: panel.TabKey[],
): void =>
  act(() => {
    store.dispatch(Session.Panel.internalSelectTab({ key, tabKey, otherTabKeys }));
    store.dispatch(Session.Panel.startOverlaying({}));
  });

const mountCount = (key: panel.Key): number => mounts.filter((k) => k === key).length;

describe("Panel.Mosaic keep-alive", () => {
  beforeEach(() => {
    mounts.length = 0;
    unmounts.length = 0;
  });

  it("should keep a panel mounted and reattach it across switches", async () => {
    const a = await probePanel();
    const b = await probePanel();
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: a.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${a.key}`)).toBeTruthy());
    expect(mountCount(a.key)).toBe(1);

    act(() => {
      store.dispatch(Session.Panel.select({ key: b.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${b.key}`)).toBeTruthy());
    // The first panel leaves the document (its portal element detaches) but its
    // React tree stays mounted.
    expect(screen.queryByText(`content-${a.key}`)).toBeNull();
    expect(unmounts).toHaveLength(0);

    act(() => {
      store.dispatch(Session.Panel.select({ key: a.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${a.key}`)).toBeTruthy());
    // Reattached, not remounted.
    expect(mountCount(a.key)).toBe(1);
    expect(unmounts).toHaveLength(0);
  });

  // Regression: the keep-alive set is excluded from persistence, so a reload
  // restored a selected panel with nothing portaled in and the mosaic came up
  // blank until the user picked another panel.
  it("should render a panel selected before a reload", async () => {
    const a = await probePanel();
    const { wrapper } = await setup(hydrated(a.key));
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    await waitFor(() => expect(screen.getByText(`content-${a.key}`)).toBeTruthy());
  });

  // With no panel open there is no leaf to drop onto, so the empty state is the drop
  // target itself, standing in with the root key and center.
  it("should report a file dropped on the empty state at the root", async () => {
    const onFileDrop = vi.fn();
    const { wrapper } = await setup();
    render(
      <Haul.Provider>
        <FileDragSource />
        <Panel.Mosaic onCreateTab={createTab} onFileDrop={onFileDrop} />
      </Haul.Provider>,
      { wrapper },
    );
    await screen.findByText("No panels open");
    const empty = getBySelector<HTMLElement>(document, ".console-mosaic--empty");
    act(() => startFileDrag());
    await waitFor(() => expect(empty.hasAttribute("data-droppable")).toBe(true));
    expect(dropHighlight(empty)).toBe("light");
    fireEvent.dragEnter(empty);
    await waitFor(() => expect(empty.hasAttribute("data-drag-over")).toBe(true));
    expect(dropHighlight(empty)).toBe("strong");
    fireFileDrop(empty, [
      fakeFileEntry(createJSONFile("widget.json", { type: "log" })),
    ]);
    await waitFor(() => expect(onFileDrop).toHaveBeenCalledTimes(1));
    expect(onFileDrop.mock.calls[0][0]).toMatchObject({
      nodeKey: panel.ROOT_NODE_KEY,
      location: "center",
    });
  });

  it("should show the empty state while keeping visited panels mounted", async () => {
    const a = await probePanel();
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: a.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${a.key}`)).toBeTruthy());

    act(() => {
      store.dispatch(Session.Panel.clearSelected({}));
    });
    await waitFor(() => expect(screen.getByText("No panels open")).toBeTruthy());
    expect(unmounts).toHaveLength(0);
  });

  // Without this the keep-alive set grows for the window's whole lifetime, and
  // every visited panel keeps streaming its channels with nothing on screen.
  it("should unmount the least recently selected panel past the cap", async () => {
    const panels: panel.Panel[] = [];
    for (let i = 0; i < 6; i++) panels.push(await probePanel());
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    for (const { key } of panels) {
      act(() => {
        store.dispatch(Session.Panel.select({ key }));
      });
      await waitFor(() => expect(screen.getByText(`content-${key}`)).toBeTruthy());
    }

    // The first five stay mounted through the sixth selection; only the least
    // recently selected one is released.
    expect(unmounts).toEqual([panels[0].key]);
    expect(mountCount(panels[1].key)).toBe(1);
  });

  it("should unmount a panel deleted while another is selected", async () => {
    const a = await probePanel();
    const b = await probePanel();
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: a.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${a.key}`)).toBeTruthy());
    act(() => {
      store.dispatch(Session.Panel.select({ key: b.key }));
    });
    await waitFor(() => expect(screen.getByText(`content-${b.key}`)).toBeTruthy());

    act(() => {
      store.dispatch(Session.Panel.remove({ keys: a.key }));
    });
    await waitFor(() => expect(unmounts).toEqual([a.key]));
    expect(screen.getByText(`content-${b.key}`)).toBeTruthy();
  });
});

describe("Panel.Mosaic tab names", () => {
  const renderPanel = async (
    tab: panel.Tab,
    project?: project.Key,
    onStatuses: (statuses: Status.NotificationSpec[]) => void = () => {},
  ): Promise<void> => {
    const { key } = await createServerPanel(
      client,
      { variant: "leaf", tabs: [tab] },
      project,
    );
    const { wrapper } = await setup(hydrated(key));
    render(
      <>
        <Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />
        <CaptureStatuses onStatuses={onStatuses} />
      </>,
      { wrapper, onCaughtError: () => {} },
    );
    await screen.findByText(`content-${key}`);
  };

  it("should fade the long name of a deleted component", async () => {
    const project = await createPanelProject(client);
    const name = `${uniqueName("plot")} with a long name `.repeat(4).trim();
    const plot = await client.linePlots.create({ project, name });
    await renderPanel(
      {
        variant: "resource",
        key: uuid.create(),
        resource: lineplot.resourceID(plot.key),
      },
      project,
    );
    await act(async () => await client.linePlots.delete(plot.key));
    const text = await screen.findByText(name);
    expect(text.scrollWidth).toBeGreaterThan(text.clientWidth);
  });

  it("should say that a component is too large to restore, with no size or URL", async () => {
    const project = await createPanelProject(client);
    const name = uniqueName("plot");
    const plot = await client.linePlots.create({ project, name });
    let statuses: Status.NotificationSpec[] = [];
    await renderPanel(
      {
        variant: "resource",
        key: uuid.create(),
        resource: lineplot.resourceID(plot.key),
      },
      project,
      (s) => (statuses = s),
    );
    await act(async () => await client.linePlots.delete(plot.key));
    fireEvent.click(await screen.findByRole("button", { name: "Restore" }));
    await waitFor(() => expect(statuses).toHaveLength(1));
    expect(statuses[0]).toMatchObject({
      variant: "error",
      name,
      message: "Failed to restore resource",
      description: "The resource is larger than the Core takes.",
    });
    expect(statuses[0]).not.toHaveProperty("details");
  });

  it("should say that a component with no document is not found", async () => {
    await renderPanel({ variant: "view", key: uuid.create(), type: "missingProbe" });
    expect(await screen.findByText("Not found")).toBeTruthy();
  });
});

describe("Panel.Mosaic not found", () => {
  it("should load the panel when retry is clicked after it exists again", async () => {
    const key = uuid.create();
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
      onCaughtError: () => {},
    });

    // The suspending read must be awaited: a component that suspends inside a
    // synchronous act never resumes.
    await act(async () => {
      store.dispatch(Session.Panel.select({ key }));
    });
    // The read holds a not-found open for a window before settling, in case the
    // reference outran its document's create broadcast.
    await screen.findByText(/could not be found/, {}, { timeout: 10000 });

    await client.panels.create({
      key,
      name: uniqueName("panel"),
      root: {
        variant: "leaf",
        tabs: [{ variant: "view", key: uuid.create(), type: "probe" }],
      },
      project: await createPanelProject(client),
    });
    fireEvent.click(screen.getByText("Retry"));
    await waitFor(() => expect(screen.getByText(`content-${key}`)).toBeTruthy());
  });
});

describe("Panel.Mosaic overlay", () => {
  beforeEach(() => {
    tabMounts.length = 0;
    tabUnmounts.length = 0;
  });

  const tabProbeTab = (): panel.Tab => ({
    variant: "view",
    key: uuid.create(),
    type: "tabProbe",
  });

  const tabMountCount = (key: panel.TabKey): number =>
    tabMounts.filter((k) => k === key).length;

  it("should collapse a split panel to the overlaid tab and restore it on exit", async () => {
    const tabA = tabProbeTab();
    const tabB = tabProbeTab();
    const pan = await createServerPanel(client, {
      variant: "split",
      direction: "x",
      size: 0.5,
      first: { variant: "leaf", tabs: [tabA] },
      last: { variant: "leaf", tabs: [tabB] },
    });
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: pan.key }));
    });
    await waitFor(() => {
      expect(screen.getByText(`tab-content-${tabA.key}`)).toBeTruthy();
      expect(screen.getByText(`tab-content-${tabB.key}`)).toBeTruthy();
    });

    overlay(store, pan.key, tabA.key, [tabA.key]);
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());
    // Only the overlaid tab stays in the document; the other leaf's content
    // detaches but its React tree stays mounted.
    expect(screen.getByText(`tab-content-${tabA.key}`)).toBeTruthy();
    expect(screen.queryByText(`tab-content-${tabB.key}`)).toBeNull();
    expect(tabUnmounts).toHaveLength(0);

    fireEvent.click(screen.getByText("Exit focus"));
    await waitFor(() => {
      expect(screen.getByText(`tab-content-${tabA.key}`)).toBeTruthy();
      expect(screen.getByText(`tab-content-${tabB.key}`)).toBeTruthy();
    });
    // Reattached, not remounted.
    expect(screen.queryByText("Exit focus")).toBeNull();
    expect(tabMountCount(tabA.key)).toBe(1);
    expect(tabMountCount(tabB.key)).toBe(1);
    expect(tabUnmounts).toHaveLength(0);
  });

  it("should hide the split items while the tab is focused", async () => {
    const tabA = tabProbeTab();
    const tabB = tabProbeTab();
    const pan = await createServerPanel(client, {
      variant: "leaf",
      tabs: [tabA, tabB],
    });
    const proj = await client.projects.create({ name: uniqueName("proj") });
    const { wrapper, store } = await setup(withSelectedProject(proj.key));
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: pan.key }));
    });
    await waitFor(() => expect(screen.getAllByText("probe")).toHaveLength(2));

    fireEvent.contextMenu(screen.getAllByText("probe")[0]);
    await screen.findByText("Split horizontally");
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });

    overlay(store, pan.key, tabA.key, [tabA.key, tabB.key]);
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());

    fireEvent.contextMenu(screen.getAllByText("probe")[0]);
    await screen.findByText("Close");
    expect(screen.queryByText("Split horizontally")).toBeNull();
    expect(screen.queryByText("Split vertically")).toBeNull();
  });

  it("should end the overlay on Escape", async () => {
    const tab = tabProbeTab();
    const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });
    act(() => {
      store.dispatch(Session.Panel.select({ key: pan.key }));
    });
    await waitFor(() =>
      expect(screen.getByText(`tab-content-${tab.key}`)).toBeTruthy(),
    );
    overlay(store, pan.key, tab.key, [tab.key]);
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    await waitFor(() => expect(screen.queryByText("Exit focus")).toBeNull());
  });

  it("should leave Escape to the content while it has a use for it", async () => {
    cancelRuns.length = 0;
    const tab: panel.Tab = { variant: "view", key: uuid.create(), type: "cancelProbe" };
    const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });
    act(() => {
      store.dispatch(Session.Panel.select({ key: pan.key }));
    });
    await waitFor(() =>
      expect(screen.getByText(`tab-content-${tab.key}`)).toBeTruthy(),
    );
    overlay(store, pan.key, tab.key, [tab.key]);
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    expect(cancelRuns).toEqual([tab.key]);
    expect(screen.getByText("Exit focus")).toBeTruthy();
  });

  it("should carry overlay mode to the newly selected panel on switch", async () => {
    const tabA = tabProbeTab();
    const a = await createServerPanel(client, { variant: "leaf", tabs: [tabA] });
    const tabB = tabProbeTab();
    const b = await createServerPanel(client, { variant: "leaf", tabs: [tabB] });
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });

    act(() => {
      store.dispatch(Session.Panel.select({ key: a.key }));
      // The tab-selection synchronizer doesn't run in this harness, so panel
      // b's focused tab is seeded the way visiting it would.
      store.dispatch(
        Session.Panel.internalSelectTab({
          key: b.key,
          tabKey: tabB.key,
          otherTabKeys: [],
        }),
      );
    });
    await waitFor(() =>
      expect(screen.getByText(`tab-content-${tabA.key}`)).toBeTruthy(),
    );
    overlay(store, a.key, tabA.key, []);
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());

    // Overlay is window-level: the newly selected panel shows its own focused
    // tab overlaid, while the background panel detaches without unmounting.
    act(() => {
      store.dispatch(Session.Panel.select({ key: b.key }));
    });
    await waitFor(() =>
      expect(screen.getByText(`tab-content-${tabB.key}`)).toBeTruthy(),
    );
    await waitFor(() => expect(screen.getByText("Exit focus")).toBeTruthy());
    expect(screen.queryByText(`tab-content-${tabA.key}`)).toBeNull();
    expect(tabUnmounts).toHaveLength(0);
  });
});

describe("Panel.Mosaic flash", () => {
  it("should show the flash of the session, then end it there", async () => {
    const tabKey = uuid.create();
    const { key } = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: tabKey, type: "probe" }],
    });
    const { wrapper, store } = await setup(hydrated(key));
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });
    await screen.findByText(`content-${key}`);
    const flashes = () => document.querySelectorAll(".pluto-panel-mosaic__flash");
    await withMotionAsync(async () => {
      act(() => void store.dispatch(Session.Panel.flashTab({ tabKey })));
      expect(flashes()).toHaveLength(2);
      await waitFor(() => expect(flashes()).toHaveLength(0), { timeout: 5000 });
    });
    const { flashing } = Session.Panel.selectActiveWindow(store.getState())!.state;
    expect(flashing).toBeUndefined();
  });
});

describe("Panel.Mosaic mark", () => {
  const held = () => document.querySelectorAll(".pluto-panel-mosaic__flash--held");

  it("should hold a mark on the tab of the marked resource until it clears", async () => {
    const project = await createPanelProject(client);
    const plot = await client.linePlots.create({ project, name: uniqueName("plot") });
    const id = lineplot.resourceID(plot.key);
    const other = lineplot.resourceID(
      (await client.linePlots.create({ project, name: uniqueName("other") })).key,
    );
    const { key } = await createServerPanel(
      client,
      {
        variant: "leaf",
        tabs: [{ variant: "resource", key: uuid.create(), resource: id }],
      },
      project,
    );
    const { wrapper, store } = await setup(hydrated(key));
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });
    await screen.findByText(`content-${key}`);
    act(() => void store.dispatch(Session.Panel.mark({ id: other })));
    expect(held()).toHaveLength(0);
    act(() => void store.dispatch(Session.Panel.mark({ id })));
    await waitFor(() => expect(held()).toHaveLength(2));
    act(() => void store.dispatch(Session.Panel.clearMarked({ id })));
    expect(held()).toHaveLength(0);
  });
});

describe("Panel.Mosaic key area", () => {
  beforeEach(() => {
    commandRuns.length = 0;
  });

  const keyProbeTab = (): panel.Tab => ({
    variant: "view",
    key: uuid.create(),
    type: "keyProbe",
  });

  const pressF8 = (): void => {
    fireEvent.keyDown(document.body, { code: "F8", key: "F8" });
    fireEvent.keyUp(document.body, { code: "F8", key: "F8" });
  };

  it("should only let the focused tab hear a key", async () => {
    const tabA = keyProbeTab();
    const tabB = keyProbeTab();
    const pan = await createServerPanel(client, {
      variant: "split",
      direction: "x",
      size: 0.5,
      first: { variant: "leaf", tabs: [tabA] },
      last: { variant: "leaf", tabs: [tabB] },
    });
    const { wrapper, store } = await setup();
    render(<Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />, {
      wrapper,
    });
    act(() => void store.dispatch(Session.Panel.select({ key: pan.key })));
    await waitFor(() => {
      expect(screen.getByText(`tab-content-${tabA.key}`)).toBeTruthy();
      expect(screen.getByText(`tab-content-${tabB.key}`)).toBeTruthy();
    });
    act(
      () =>
        void store.dispatch(
          Session.Panel.internalSelectTab({
            key: pan.key,
            tabKey: tabA.key,
            otherTabKeys: [tabA.key],
          }),
        ),
    );
    pressF8();
    expect(commandRuns).toEqual([tabA.key]);
  });
});

describe("Panel.Mosaic empty state permissions", () => {
  const renderEmpty = async (as: Client) => {
    const { wrapper } = await setup(undefined, as);
    render(<Panel.Mosaic onCreateTab={createTab} />, { wrapper });
    await screen.findByText("No panels open");
  };

  it.each<BuiltinRole>(["Viewer", "Operator"])(
    "should withhold the create action from a %s",
    async (role) => {
      await renderEmpty(await roles.get(role));
      expect(screen.queryByText("Create panel")).toBeNull();
    },
  );

  it("should offer the create action to an engineer", async () => {
    await renderEmpty(await roles.get("Engineer"));
    expect(await screen.findByText("Create panel")).toBeTruthy();
  });
});

describe("Panel.Mosaic channel drop", () => {
  const createChannel = async (
    dataType: DataType,
    overrides: Partial<channel.New> = {},
  ): Promise<channel.Channel> =>
    await client.channels.create({ name: uniqueName("ch"), dataType, ...overrides });

  // Shows the hauled count, so a spec knows the drag has rendered before it reads a
  // highlight. It shows the plot grant too: a drag carries the plot item only once the
  // grant has loaded.
  const ChannelSource = ({ keys }: { keys: channel.Key[] }): ReactElement => {
    const { startDrag } = Haul.useDrag({ type: "test-source" });
    const { items } = Haul.useDraggingState();
    const synnax = Synnax.use();
    const granted = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
    return (
      <button
        aria-label="Drag channel"
        onDragStart={(event) =>
          startDrag({
            event,
            items: [
              ...keys.map(Channel.createHaulItem),
              ...(synnax == null ? [] : LinePlot.createHaulItems(keys, synnax)),
            ],
            preview: null,
          })
        }
      >
        {`hauling ${items.length}`}
        {granted && " plot granted"}
      </button>
    );
  };

  interface Point {
    clientX: number;
    clientY: number;
  }

  interface RenderOptions {
    /** A panel to select. Its project is selected too, so a non-admin user sees it. */
    selected?: panel.Panel;
    as?: Client;
    /** Whether the user may create a plot, which the drag waits on. */
    granted?: boolean;
  }

  const renderWithSource = async (
    keys: channel.Key[],
    { selected, as = client, granted = true }: RenderOptions = {},
  ): Promise<{
    store: TestStore;
    drop: (target: Element, at?: Point) => void;
    onStatuses: Mock<CaptureStatusesProps["onStatuses"]>;
  }> => {
    const proj =
      selected?.project ??
      (await client.projects.create({ name: uniqueName("proj") })).key;
    const { wrapper, store } = await setup(
      withSelectedProject(proj, selected == null ? undefined : hydrated(selected.key)),
      as,
    );
    const onStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
    render(
      <Haul.Provider>
        <ChannelSource keys={keys} />
        <Panel.Mosaic onCreateTab={createTab} onFileDrop={noopFileDrop} />
        <CaptureStatuses onStatuses={onStatuses} />
      </Haul.Provider>,
      { wrapper },
    );
    const drag = { dataTransfer: new DataTransfer() };
    const source = await screen.findByRole("button", { name: "Drag channel" });
    if (granted) await screen.findByText(/plot granted/);
    fireEvent.dragStart(source, drag);
    await screen.findByText(/hauling [1-9]/);
    return {
      store,
      drop: (target, at) => fireEvent.drop(target, { ...drag, ...at }),
      onStatuses,
    };
  };

  const center = (el: Element): Point => {
    const b = el.getBoundingClientRect();
    return { clientX: b.left + b.width / 2, clientY: b.top + b.height / 2 };
  };

  const rightEdge = (el: Element): Point => {
    const b = el.getBoundingClientRect();
    return { clientX: b.right - 2, clientY: b.top + b.height / 2 };
  };

  const tabPanel = async (type: string): Promise<panel.Panel> =>
    await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: uuid.create(), type }],
    });

  const plotIn = async (key: panel.Key): Promise<lineplot.LinePlot> => {
    const tab = await waitFor(async () => {
      const { root } = await client.panels.retrieve(key);
      const found = panel
        .tabs(root)
        .find((t) => t.variant === "resource" && t.resource.type === "lineplot");
      expect(found).toBeDefined();
      return found;
    });
    if (tab?.variant !== "resource") throw new Error("no line plot tab");
    return await client.linePlots.retrieve(tab.resource.key);
  };

  it("should open a plot of a channel dropped with no panel open", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const { store, drop } = await renderWithSource([ch.key]);
    const empty = getBySelector<HTMLElement>(document, ".console-mosaic--empty");
    await waitFor(() => expect(empty.hasAttribute("data-droppable")).toBe(true));
    expect(dropHighlight(empty)).toBe("light");
    drop(empty);
    const key = await waitFor(() => {
      const selected = Session.Panel.selectSelected(store.getState());
      expect(selected).toBeDefined();
      return selected as panel.Key;
    });
    const { channels } = await plotIn(key);
    expect(channels.y1).toEqual([ch.key]);
  });

  it("should open a plot of a channel dropped on an empty pane", async () => {
    const ch = await createChannel(DataType.FLOAT64);
    const pan = await createServerPanel(client, { variant: "leaf", tabs: [] });
    const { drop } = await renderWithSource([ch.key], { selected: pan });
    await screen.findByText("No components open");
    const pane = getBySelector<HTMLElement>(document, ".console-mosaic__empty-content");
    drop(pane);
    const { channels } = await plotIn(pan.key);
    expect(channels.y1).toEqual([ch.key]);
  });

  it("should open a plot in the pane whose tab strip takes the channel", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const pan = await tabPanel("probe");
    const { drop } = await renderWithSource([ch.key], { selected: pan });
    await screen.findByText(`content-${pan.key}`);
    const strip = getBySelector<HTMLElement>(document, '[role="tablist"]');
    drop(strip, center(strip));
    const { channels } = await plotIn(pan.key);
    expect(channels.y1).toEqual([ch.key]);
    const { root } = await client.panels.retrieve(pan.key);
    expect(root.variant).toEqual("leaf");
    expect(panel.tabs(root)).toHaveLength(2);
  });

  it("should split the pane when the channel drops near its edge", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const pan = await tabPanel("probe");
    const { drop } = await renderWithSource([ch.key], { selected: pan });
    const content = await screen.findByText(`content-${pan.key}`);
    // The content's own drop target marks itself droppable while the drag is over.
    const target = await waitFor(() => {
      const el = content.closest("[data-droppable]");
      expect(el).not.toBeNull();
      return el!;
    });
    drop(content, rightEdge(target));
    const { channels } = await plotIn(pan.key);
    expect(channels.y1).toEqual([ch.key]);
    const { root } = await client.panels.retrieve(pan.key);
    expect(root.variant).toEqual("split");
  });

  it("should leave the drop to content that takes channels", async () => {
    channelDrops.length = 0;
    const ch = await createChannel(DataType.FLOAT32);
    const pan = await tabPanel("channelProbe");
    const { drop } = await renderWithSource([ch.key], { selected: pan });
    const target = await screen.findByText("channel probe");
    drop(target, center(target));
    expect(channelDrops).toEqual([[ch.key]]);
    await expect(
      waitFor(
        async () =>
          expect(panel.tabs((await client.panels.retrieve(pan.key)).root)).toHaveLength(
            2,
          ),
        { timeout: 300 },
      ),
    ).rejects.toThrow();
  });

  describe("channels that one plot of the project cannot show", () => {
    const createProject = async (): Promise<project.Key> =>
      await createPanelProject(client);

    it.each([
      {
        name: "channels of another project",
        reason: PlatformPanel.OTHER_PROJECT,
        create: async () => {
          const project = await createProject();
          return [await createChannel(DataType.FLOAT32, { project })];
        },
      },
      {
        name: "channels of several projects",
        reason: "Select channels of one project to show them",
        create: async () => [
          await createChannel(DataType.FLOAT32, { project: await createProject() }),
          await createChannel(DataType.FLOAT32, { project: await createProject() }),
        ],
      },
      {
        name: "more channels than one plot shows",
        reason: LinePlot.TOO_MANY,
        create: async () =>
          await client.channels.create(
            Array.from({ length: LinePlot.MAX_LINES + 1 }, () => ({
              name: uniqueName("many"),
              dataType: DataType.FLOAT64,
            })),
          ),
      },
    ])("should refuse $name and say why", async ({ reason, create }) => {
      const channels = await create();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [] });
      const { drop, onStatuses } = await renderWithSource(
        channels.map(({ key }) => key),
        { selected: pan },
      );
      await screen.findByText("No components open");
      drop(getBySelector<HTMLElement>(document, ".console-mosaic__empty-content"));
      await waitFor(() => expect(onStatuses.mock.lastCall?.[0]).toHaveLength(1));
      expect(onStatuses.mock.lastCall?.[0][0]).toMatchObject({
        message: "Failed to open tab",
        description: reason,
      });
      expect(panel.tabs((await client.panels.retrieve(pan.key)).root)).toEqual([]);
      const plots = await client.linePlots.retrieve({
        where: { projects: [pan.project!] },
      });
      expect(plots).toEqual([]);
    });
  });

  // A refusal shows no highlight. The grants load after the drag renders, so the
  // target must refuse the drag for a while, not only at first. The wait reads the
  // attribute: dropHighlight adds a probe element, which reruns waitFor without end.
  const expectNoHighlight = async (target: Element): Promise<void> => {
    expect(dropHighlight(target)).toBe("none");
    await expect(
      waitFor(() => expect(target.hasAttribute("data-droppable")).toBe(true), {
        timeout: 500,
      }),
    ).rejects.toThrow();
  };

  const expectNoPanel = async (store: TestStore): Promise<void> =>
    await expect(
      waitFor(
        () => expect(Session.Panel.selectSelected(store.getState())).toBeDefined(),
        { timeout: 300 },
      ),
    ).rejects.toThrow();

  const READ: TestPolicy = {
    name: "read",
    objects: [
      channel.TYPE_RESOURCE_ID,
      panel.TYPE_RESOURCE_ID,
      lineplot.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
      user.TYPE_RESOURCE_ID,
      framer.TYPE_RESOURCE_ID,
      access.role.TYPE_RESOURCE_ID,
      access.policy.TYPE_RESOURCE_ID,
      group.TYPE_RESOURCE_ID,
      label.TYPE_RESOURCE_ID,
      ranger.TYPE_RESOURCE_ID,
    ],
    actions: ["retrieve"],
  };

  const clientWith = async (...pols: TestPolicy[]): Promise<Client> =>
    await createTestClientWithPolicy(client, [READ, ...pols]);

  it("should leave out of the plot the channels that open in a log", async () => {
    const data = await createChannel(DataType.FLOAT32);
    const stamps = await createChannel(DataType.TIMESTAMP);
    const unwritten = await createChannel(DataType.FLOAT32, { virtual: true });
    const calculated = await createTestCalculatedChannel(client);
    const pan = await createServerPanel(client, { variant: "leaf", tabs: [] });
    const { drop } = await renderWithSource(
      [stamps.key, data.key, unwritten.key, calculated.key],
      { selected: pan },
    );
    await screen.findByText("No components open");
    drop(getBySelector<HTMLElement>(document, ".console-mosaic__empty-content"));
    const { channels } = await plotIn(pan.key);
    expect(channels.y1).toEqual([data.key, calculated.key]);
  });

  it.each([
    { name: "a string channel", dataType: DataType.STRING, virtual: true },
    { name: "a timestamp channel", dataType: DataType.TIMESTAMP, virtual: false },
    {
      name: "a virtual channel that no calculation writes",
      dataType: DataType.FLOAT32,
      virtual: true,
    },
  ])("should refuse $name", async ({ dataType, virtual }) => {
    const ch = await createChannel(dataType, { virtual });
    const { store, drop } = await renderWithSource([ch.key]);
    const empty = getBySelector<HTMLElement>(document, ".console-mosaic--empty");
    await expectNoHighlight(empty);
    drop(empty);
    await expectNoPanel(store);
  });

  it("should refuse a channel from a user who cannot create a plot", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const as = await clientWith({
      name: "panels",
      objects: [panel.TYPE_RESOURCE_ID],
      actions: ["create", "update"],
    });
    const { store, drop } = await renderWithSource([ch.key], { as, granted: false });
    // The panel grant has loaded once the create action shows.
    await screen.findByText("Create panel");
    const empty = getBySelector<HTMLElement>(document, ".console-mosaic--empty");
    await expectNoHighlight(empty);
    drop(empty);
    await expectNoPanel(store);
  });

  it("should refuse a channel on a pane the user cannot edit", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const as = await clientWith(
      {
        name: "create",
        objects: [lineplot.TYPE_RESOURCE_ID, panel.TYPE_RESOURCE_ID],
        actions: ["create"],
      },
      { name: "projects", objects: [project.TYPE_RESOURCE_ID], actions: ["update"] },
    );
    // A shared panel has no owner, so with no update grant the user cannot edit it.
    const pan = await as.panels.create({
      key: uuid.create(),
      name: uniqueName("panel"),
      root: { variant: "leaf", tabs: [] },
      project: await createPanelProject(client),
    });
    const { drop } = await renderWithSource([ch.key], { selected: pan, as });
    await screen.findByText("No components open");
    const pane = getBySelector<HTMLElement>(document, ".console-mosaic__empty-content");
    await expectNoHighlight(pane);
    drop(pane);
    await expect(
      waitFor(
        async () =>
          expect(panel.tabs((await client.panels.retrieve(pan.key)).root)).not.toEqual(
            [],
          ),
        { timeout: 300 },
      ),
    ).rejects.toThrow();
  });
});
