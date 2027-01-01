// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  lineplot,
  NotFoundError,
  panel,
  type project,
  type Synnax,
  TooLargeError,
} from "@synnaxlabs/client";
import {
  type BuiltinRole,
  createPanelProject,
  createTestClient,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight, withMotionAsync } from "@synnaxlabs/lyra/styletest";
import { Text } from "@synnaxlabs/lyra/text";
import { LinePlot, Panel as PPanel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useEffect } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Panel } from "@/feature/panel";
import {
  createJSONFile,
  fakeFileEntry,
  FileDragSource,
  fireFileDrop,
  startFileDrag,
} from "@/platform/fs/testutil";
import { Panel as PlatformPanel } from "@/platform/panel";
import { createServerPanel } from "@/platform/panel/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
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
    Guard: PlatformPanel.createGuard(LinePlot),
    restore: async () => {
      throw new TooLargeError("the request to http://core has 5349087 bytes");
    },
  },
  probe: { title: "Probe", Content: ProbeContent, Name: ProbeName, Icon: ProbeIcon },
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
  as: Synnax = client,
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
    await waitFor(() => expect(dropHighlight(empty)).toBe("light"));
    fireEvent.dragEnter(empty);
    await waitFor(() => expect(dropHighlight(empty)).toBe("strong"));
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
  const renderEmpty = async (as: Synnax) => {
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
