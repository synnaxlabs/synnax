// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, panel, type Synnax as Client } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Panel as PPanel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Command } from "@/app/command";
import { Mosaic } from "@/app/mosaic";
import { Vis } from "@/app/vis";
import { Panel as PlatformPanel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { Selector } from "@/platform/selector";
import { Session } from "@/session";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  createTestClientWithHeldGrants,
  renderSuspended,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const keyEvent = (key: string): KeyboardEventInit => ({
  key,
  code: `Key${key.toUpperCase()}`,
  ctrlKey: true,
});

const hold = (key: string): void => {
  fireEvent.keyDown(document.body, keyEvent(key));
};

const release = (key: string): void => {
  fireEvent.keyUp(document.body, keyEvent(key));
};

const press = (key: string): void => {
  hold(key);
  release(key);
};

// Holds the key past the time window close waits for, then lets it go.
const holdPastClose = (key: string): void => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  act(() => hold(key));
  act(() => void vi.advanceTimersByTime(400));
  act(() => release(key));
  vi.useRealTimers();
};

const isWindowOpen = (store: TestStore): boolean =>
  Drift.selectWindow(store.getState()) != null;

const ProbeContent: PlatformPanel.Content = () => {
  const tabKey = PPanel.useTabKey();
  const overlaid = Session.Panel.useSelectIsTabOverlaid();
  return <Text.Text>{`${tabKey} ${overlaid ? "focused" : "in panel"}`}</Text.Text>;
};

const tabName = (tabKey: panel.TabKey): string => `name ${tabKey}`;

const ProbeName: PlatformPanel.TabName = () => {
  const tabKey = PPanel.useTabKey();
  return (
    <Text.Editable
      id={PlatformPanel.tabNameID(tabKey)}
      value={tabName(tabKey)}
      onChange={() => {}}
    />
  );
};

const PROBE: PlatformPanel.Tab = {
  title: "Probe",
  Content: ProbeContent,
  Name: ProbeName,
  Icon: () => <Icon.Visualize />,
};

const REGISTRY: PlatformPanel.Tabs = {
  probe: PROBE,
  log: PROBE,
  [Selector.TAB_TYPE]: PROBE,
};

// Shows what the window knows of the user's grants, so a spec can wait for them.
const GrantProbe = (): ReactElement => {
  const canEdit = PlatformPanel.useCanEditActive();
  const canCreate = Vis.useSelectorVisible();
  return (
    <Text.Text>{`can edit ${String(canEdit)}, can create ${canCreate}`}</Text.Text>
  );
};

const viewTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "probe",
});

const leafTabs = async (key: panel.Key): Promise<panel.Tab[]> => {
  const { root } = await client.panels.retrieve(key);
  if (root.variant !== "leaf") throw new Error("expected a single-leaf root");
  return root.tabs;
};

/** Makes tabKey the focused tab of the window's selected panel. */
const focusTab = (store: TestStore, key: panel.Key, tabKey: panel.TabKey): void =>
  act(() => {
    store.dispatch(
      Session.Panel.internalSelectTab({ key, tabKey, otherTabKeys: [tabKey] }),
    );
  });

// The handlers of a window that shows its workspace.
const Handlers = (): ReactElement => (
  <>
    <Command.Handlers />
    <Command.WorkspaceHandlers />
  </>
);

// Renders what owns the keys of a window: the window's handlers and the mosaic, whose
// focused tab provides the tab keys.
const renderWindow = async (
  pan: panel.Panel,
  as: Client = client,
  skipPermissionLoad?: boolean,
): Promise<TestStore> => {
  const { wrapper: Panels, store } = await createPanelWrapper({
    client: as,
    panelKey: pan.key,
    project: await createPanelProject(client),
    skipPermissionLoad,
    bindings: Command.BINDINGS,
  });
  await primePanel(Panels, pan.key);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Panels>
      <PlatformPanel.RendererContext value={REGISTRY}>
        <Haul.Provider>{children}</Haul.Provider>
      </PlatformPanel.RendererContext>
    </Panels>
  );
  await renderSuspended(
    <>
      <Handlers />
      <GrantProbe />
      <Mosaic.Mosaic />
    </>,
    { wrapper: Wrapper },
  );
  return store;
};

// The keys that need no Core: the handlers alone, with no client.
const renderHandlers = async (): Promise<TestStore> => {
  const { wrapper, store } = await createConsoleWrapper({
    client: null,
    bindings: Command.BINDINGS,
  });
  render(<Handlers />, { wrapper });
  return store;
};

describe("app/command handlers", () => {
  beforeEach(() => {
    mocks.engine = "tauri";
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  describe("bindings", () => {
    const bound = (bindings: Record<string, string[]>): string[] =>
      Object.values(bindings).flat();

    it("should bind the keys a browser keeps in the desktop app", () => {
      expect(bound(Command.BINDINGS)).toContain("Mod+W");
      expect(bound(Command.BINDINGS)).toContain("Mod+T");
    });

    // BINDINGS is computed once at load, so the browser needs a fresh module.
    it("should leave unbound the keys a browser keeps for itself", async () => {
      mocks.engine = "web";
      vi.resetModules();
      const { Command: Web } = await import("@/app/command");
      expect(bound(Web.BINDINGS)).not.toContain("Mod+W");
      expect(bound(Web.BINDINGS)).not.toContain("Mod+T");
      expect(bound(Web.BINDINGS)).toContain("Mod+P");
    });
  });

  describe("close window", () => {
    it("should close the window when the key is held", async () => {
      const store = await renderHandlers();
      holdPastClose("w");
      expect(isWindowOpen(store)).toBe(false);
    });

    it("should keep the window when the key is released first", async () => {
      const store = await renderHandlers();
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      act(() => press("w"));
      act(() => void vi.advanceTimersByTime(400));
      expect(isWindowOpen(store)).toBe(true);
    });

    it("should keep the window when it loses focus during the hold", async () => {
      const store = await renderHandlers();
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      act(() => hold("w"));
      act(() => void fireEvent.blur(window));
      act(() => void vi.advanceTimersByTime(400));
      expect(isWindowOpen(store)).toBe(true);
    });

    // A browser page cannot close its own tab, so the reducer must not drop the
    // window either: the panel selectors key off it.
    it("should keep the window in the browser", async () => {
      mocks.engine = "web";
      const store = await renderHandlers();
      holdPastClose("w");
      expect(isWindowOpen(store)).toBe(true);
    });
  });

  describe("open window", () => {
    const PANEL = uuid.create();

    const openedWindows = (store: TestStore): string[] =>
      Drift.selectWindows(store.getState())
        .filter(({ key, reserved }) => key !== Drift.MAIN_WINDOW && reserved)
        .map(({ key }) => key);

    it("should open a window on the selected panel", async () => {
      const store = await renderHandlers();
      act(() => void store.dispatch(Session.Panel.select({ key: PANEL })));
      act(() => press("o"));
      const [opened] = openedWindows(store);
      expect(opened).toBeDefined();
      expect(store.getState().panels.windows[opened]?.selected).toEqual(PANEL);
    });

    it("should do nothing in the browser", async () => {
      mocks.engine = "web";
      const store = await renderHandlers();
      act(() => void store.dispatch(Session.Panel.select({ key: PANEL })));
      act(() => press("o"));
      expect(openedWindows(store)).toEqual([]);
    });
  });

  describe("create tab", () => {
    it("should open a component selector tab in the selected panel", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      const store = await renderWindow(pan);
      focusTab(store, pan.key, tab.key);
      await screen.findByText(/can create true/);
      act(() => press("t"));
      await waitFor(async () => {
        const tabs = await leafTabs(pan.key);
        expect(
          tabs.some((t) => t.variant === "view" && t.type === Selector.TAB_TYPE),
        ).toBe(true);
      });
    });
  });

  describe("focus tab", () => {
    it("should toggle the focused tab in and out of focus mode", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      const store = await renderWindow(pan);
      focusTab(store, pan.key, tab.key);
      await screen.findByText(`${tab.key} in panel`);
      act(() => press("l"));
      await screen.findByText(`${tab.key} focused`);
      act(() => press("l"));
      await screen.findByText(`${tab.key} in panel`);
    });

    // Mod+Shift+L locks a schematic symbol.
    it("should stay out of focus mode on Mod+Shift+L", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      const store = await renderWindow(pan);
      focusTab(store, pan.key, tab.key);
      await screen.findByText(`${tab.key} in panel`);
      act(() => void fireEvent.keyDown(window, { ...keyEvent("L"), shiftKey: true }));
      expect(screen.queryByText(`${tab.key} focused`)).toBeNull();
    });

    it("should do nothing when no tab is focused", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      await renderWindow(pan);
      await screen.findByText(`${tab.key} in panel`);
      act(() => press("l"));
      expect(screen.queryByText(`${tab.key} focused`)).toBeNull();
    });
  });

  describe("rename tab", () => {
    const resourceTab = async (): Promise<{ pan: panel.Panel; tabKey: string }> => {
      const target = await client.logs.create({
        project: await createPanelProject(client),
        name: uniqueName("log"),
      });
      const tabKey = uuid.create();
      const pan = await createServerPanel(
        client,
        {
          variant: "leaf",
          tabs: [
            { variant: "resource", key: tabKey, resource: log.resourceID(target.key) },
          ],
        },
        target.project,
      );
      return { pan, tabKey };
    };

    it("should start an in-place edit of the focused tab's name", async () => {
      const { pan, tabKey } = await resourceTab();
      const store = await renderWindow(pan);
      focusTab(store, pan.key, tabKey);
      const name = await screen.findByText(tabName(tabKey));
      await waitFor(() => {
        act(() => press("e"));
        expect(name.getAttribute("contenteditable")).toBe("true");
      });
    });

    it("should leave the name alone when no tab is focused", async () => {
      const { pan, tabKey } = await resourceTab();
      await renderWindow(pan);
      const name = await screen.findByText(tabName(tabKey));
      act(() => press("e"));
      expect(name.getAttribute("contenteditable")).not.toBe("true");
    });

    it("should leave the name alone for a user who may not update the resource", async () => {
      const { pan, tabKey } = await resourceTab();
      const reader = await createTestClientWithGrants(client, {
        retrieve: [panel.TYPE_RESOURCE_ID, log.TYPE_RESOURCE_ID],
      });
      const store = await renderWindow(pan, reader);
      focusTab(store, pan.key, tabKey);
      await screen.findByText(/can edit false/);
      const name = await screen.findByText(tabName(tabKey));
      act(() => press("e"));
      expect(name.getAttribute("contenteditable")).not.toBe("true");
    });

    it("should leave the name of a view tab alone", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      const store = await renderWindow(pan);
      focusTab(store, pan.key, tab.key);
      await screen.findByText(/can edit true/);
      const name = await screen.findByText(tabName(tab.key));
      act(() => press("e"));
      expect(name.getAttribute("contenteditable")).not.toBe("true");
    });
  });

  describe("close tab", () => {
    it("should remove the focused tab from the panel on the Core", async () => {
      const closed = viewTab();
      const kept = viewTab();
      const pan = await createServerPanel(client, {
        variant: "leaf",
        tabs: [closed, kept],
      });
      const store = await renderWindow(pan);
      focusTab(store, pan.key, closed.key);
      await screen.findByText(/can edit true/);
      act(() => press("w"));
      await waitFor(async () => expect(await leafTabs(pan.key)).toEqual([kept]));
      expect(isWindowOpen(store)).toBe(true);
    });

    it("should do nothing until the grant to edit the panel loads", async () => {
      const closed = viewTab();
      const kept = viewTab();
      const pan = await createServerPanel(client, {
        variant: "leaf",
        tabs: [closed, kept],
      });
      const { client: editor, release: resume } = await createTestClientWithHeldGrants(
        client,
        { retrieve: [panel.TYPE_RESOURCE_ID], update: [panel.TYPE_RESOURCE_ID] },
      );
      const store = await renderWindow(pan, editor, true);
      focusTab(store, pan.key, closed.key);
      await screen.findByText(/can edit undefined/);
      holdPastClose("w");
      expect(isWindowOpen(store)).toBe(true);
      resume();
      await screen.findByText(/can edit true/);
      act(() => press("w"));
      await waitFor(async () => expect(await leafTabs(pan.key)).toEqual([kept]));
    });

    it("should close the window with no tab focused while the grant loads", async () => {
      const pan = await createServerPanel(client, {
        variant: "leaf",
        tabs: [viewTab()],
      });
      const { client: editor } = await createTestClientWithHeldGrants(client, {
        retrieve: [panel.TYPE_RESOURCE_ID],
        update: [panel.TYPE_RESOURCE_ID],
      });
      const store = await renderWindow(pan, editor, true);
      await screen.findByText(/can edit undefined/);
      holdPastClose("w");
      expect(isWindowOpen(store)).toBe(false);
    });

    it("should close the window for a user who may not edit the panel", async () => {
      const tab = viewTab();
      const pan = await createServerPanel(client, { variant: "leaf", tabs: [tab] });
      const reader = await createTestClientWithGrants(client, {
        retrieve: [panel.TYPE_RESOURCE_ID],
      });
      const store = await renderWindow(pan, reader);
      focusTab(store, pan.key, tab.key);
      await screen.findByText(/can edit false/);
      holdPastClose("w");
      expect(isWindowOpen(store)).toBe(false);
      expect(await leafTabs(pan.key)).toEqual([tab]);
    });
  });
});
