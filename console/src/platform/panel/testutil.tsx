// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, type project, type resource, type Synnax } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { type Flux, Panel as PPanel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import {
  type FC,
  Fragment,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
} from "react";
import { describe, expect, it } from "vitest";

import { Modals } from "@/platform/modals";
import type { Panel } from "@/platform/panel";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  type CreateConsoleWrapperParams,
  createTestStore,
  getBySelector,
  renderLazy,
  type TestStore,
} from "@/testutil";

/** The rendered mosaic leaf: the drop target for both tabs and OS files. */
export const getMosaicLeaf = (): HTMLElement =>
  getBySelector<HTMLElement>(document, ".pluto-mosaic__leaf");

/**
 * Persists a panel with the given tree to the Core, in the given project or in a new
 * one. A panel refuses a tab for a record of another project.
 */
export const createServerPanel = async (
  client: Synnax,
  root: panel.New["root"],
  project?: project.Key,
): Promise<panel.Panel> =>
  await client.panels.create({
    key: uuid.create(),
    name: uniqueName("panel"),
    root,
    project: project ?? (await createPanelProject(client)),
  });

export interface ResourceTab {
  panelKey: panel.Key;
  tabKey: panel.TabKey;
}

/**
 * Creates a single-leaf panel holding one resource tab for the given resource, so the
 * panel scope hooks a mounted tab content reads (useTabResource) resolve to it. Pass
 * the project of the resource, unless the resource is global.
 */
export const createResourceTab = async (
  client: Synnax,
  id: resource.ID,
  project?: project.Key,
): Promise<ResourceTab> => {
  const tabKey = uuid.create();
  const { key: panelKey } = await createServerPanel(
    client,
    { variant: "leaf", tabs: [{ variant: "resource", key: tabKey, resource: id }] },
    project,
  );
  return { panelKey, tabKey };
};

export interface PanelWrapperParams extends Pick<
  CreateConsoleWrapperParams,
  "skipPermissionLoad" | "bindings" | "additionalRegistry" | "telemetry"
> {
  client: Synnax;
  store?: TestStore;
  panelKey?: panel.Key;
  tabKey?: panel.TabKey;
  /**
   * Project selected in the session. Defaults to the project of the panel, or to a new
   * project when there is no panel.
   */
  project?: project.Key;
}

/**
 * Builds a Console wrapper nested in the Panel (and optional Tab) scope, with a project
 * selected so panel creation can parent to it. The Flux store is shared across every
 * mount of the returned wrapper, so callers prime a panel into the cache with
 * {@link primePanel} before rendering scope-reading components.
 */
export const createPanelWrapper = async ({
  client,
  store,
  panelKey,
  tabKey,
  project,
  ...rest
}: PanelWrapperParams): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  const { wrapper: Console, store: resolvedStore } = await createConsoleWrapper({
    client,
    store,
    ...rest,
  });
  const panelProject =
    project == null && panelKey != null
      ? (await client.panels.retrieve(panelKey)).project
      : undefined;
  const projectKey = project ?? panelProject ?? (await createPanelProject(client));
  resolvedStore.dispatch(Session.Project.select(projectKey));
  // A scoped panel renders because it is the window's selected panel; tab
  // focus/visibility selectors require that term.
  if (panelKey != null) {
    resolvedStore.dispatch(Session.Panel.select({ key: panelKey }));
    // The scope alone names the tab the component reads. Focus is a session term, so
    // the same tab has to win the panel's selection for it to read as focused.
    if (tabKey != null)
      resolvedStore.dispatch(
        Session.Panel.internalSelectTab({ key: panelKey, tabKey, otherTabKeys: [] }),
      );
  }
  const wrapper = ({ children }: PropsWithChildren): ReactElement => {
    let inner: ReactNode = children;
    if (tabKey != null)
      inner = (
        <PPanel.TabScope.Provider value={tabKey}>{inner}</PPanel.TabScope.Provider>
      );
    if (panelKey != null)
      inner = <PPanel.Scope.Provider value={panelKey}>{inner}</PPanel.Scope.Provider>;
    return <Console>{inner}</Console>;
  };
  return { wrapper, store: resolvedStore };
};

/**
 * Selects the panel in the session and focuses one of its tabs, as a click in the
 * mosaic does, with no panel scope around the caller.
 */
export const focusTab = (
  store: TestStore,
  key: panel.Key,
  tabKey: panel.TabKey,
): void => {
  store.dispatch(Session.Panel.select({ key }));
  store.dispatch(Session.Panel.internalSelectTab({ key, tabKey, otherTabKeys: [] }));
};

/**
 * Opens the resource in a tab of its own panel, then selects the project and focuses
 * the tab.
 */
export const focusResource = async (
  client: Synnax,
  store: TestStore,
  id: resource.ID,
  project?: project.Key,
): Promise<ResourceTab> => {
  const tab = await createResourceTab(client, id, project);
  if (project != null) store.dispatch(Session.Project.select(project));
  focusTab(store, tab.panelKey, tab.tabKey);
  return tab;
};

/**
 * Retrieves the panel into the shared Flux cache through the production query path, so
 * scope-reading selectors resolve it without a cache miss on their first render. The
 * cached document outlives the prime mount, so callers may unmount and render the unit
 * under test in a fresh mount of the same wrapper.
 */
export const primePanel = async (
  wrapper: FC<PropsWithChildren>,
  key: panel.Key,
): Promise<void> => {
  const usePanel = () => PPanel.useResult({ key }).data;
  const { result, unmount } = renderHook(usePanel, { wrapper });
  await waitFor(() => {
    if (result.current == null) throw new Error(`panel ${key} failed to load`);
  });
  unmount();
};

/** The Core that each tab of {@link renderResourceTab} connects to. */
const CORE = createCore("resource-tab");

const Deleted = ({ name }: Flux.Tombstone): ReactElement => <>{name} was deleted</>;

export interface RenderResourceTabParams extends Pick<
  PanelWrapperParams,
  "additionalRegistry" | "telemetry"
> {
  /** Creates the panel, and points its tab at another resource. */
  owner: Synnax;
  /** The client that the tab uses. */
  client: Synnax;
  tab: Panel.Tab;
  resource: resource.ID;
  /** The width of the pane that holds the tab, as CSS. */
  width?: string;
  /** Provides what the tab reads, such as the items of the tree. */
  provider?: FC<PropsWithChildren>;
}

export interface RenderedResourceTab {
  store: TestStore;
  project: project.Key;
  /** Points the tab at another resource. */
  setTabResource: (resource: resource.ID) => Promise<void>;
  /** @returns the status notifications raised so far. */
  statuses: () => Status.NotificationSpec[];
}

/** Renders the name and the content of the tab of a resource, as `client` sees them. */
export const renderResourceTab = async ({
  owner,
  client,
  tab: { Name, Content, Guard },
  resource,
  width,
  provider: Provider = Fragment,
  ...rest
}: RenderResourceTabParams): Promise<RenderedResourceTab> => {
  const { panelKey, tabKey } = await createResourceTab(owner, resource);
  const { key: project } = await owner.projects.create({ name: uniqueName("proj") });
  const { wrapper, store } = await createPanelWrapper({
    client,
    store: await createTestStore({ preloadedState: createCoreState([CORE], CORE.key) }),
    panelKey,
    tabKey,
    project,
    ...rest,
  });
  await primePanel(wrapper, panelKey);
  if (Guard == null) throw new Error("the tab of a resource needs a guard");
  let statuses: Status.NotificationSpec[] = [];
  await renderLazy(
    <Provider>
      <div style={{ width }}>
        <Guard FallbackComponent={Deleted}>
          <>
            <div role="tab">
              <Name />
            </div>
            <Content />
          </>
        </Guard>
      </div>
      <Modals.Stack />
      <CaptureStatuses onStatuses={(next) => (statuses = next)} />
    </Provider>,
    { wrapper },
  );
  const setTabResource = async (next: resource.ID): Promise<void> =>
    await act(async () => {
      await owner.panels.dispatch(panelKey, [
        panel.setTabResource({ key: tabKey, resource: next }),
      ]);
    });
  return { store, project, setTabResource, statuses: () => statuses };
};

/** Tests that an explorer's `useOpenTab` focuses an open tab or opens a new one. */
export const describeOpenExplorerTab = (
  name: string,
  { tabType, useOpenTab }: { tabType: string; useOpenTab: () => () => void },
): void => {
  const client = createTestClient();
  const other = "other";

  const openFrom = async (tabs: panel.Tab[], focused: panel.TabKey) => {
    const { key } = await createServerPanel(client, { variant: "leaf", tabs });
    const { wrapper, store } = await createPanelWrapper({
      client,
      panelKey: key,
      tabKey: focused,
    });
    await primePanel(wrapper, key);
    const { result } = renderHook(useOpenTab, { wrapper });
    await act(async () => result.current());
    return { key, store };
  };

  describe(name, () => {
    it("should focus the explorer tab already open in the panel", async () => {
      const [explorer, otherKey] = [uuid.create(), uuid.create()];
      const { key, store } = await openFrom(
        [
          { variant: "view", key: explorer, type: tabType },
          { variant: "view", key: otherKey, type: other },
        ],
        otherKey,
      );
      await waitFor(() =>
        expect(Session.Panel.selectSelectedTabs(store.getState(), key)[0]).toBe(
          explorer,
        ),
      );
      const { root } = await client.panels.retrieve(key);
      expect(panel.findTabLeaf(root, explorer)?.tabs).toHaveLength(2);
    });

    it("should open an explorer tab when the panel has none", async () => {
      const otherKey = uuid.create();
      const { key } = await openFrom(
        [{ variant: "view", key: otherKey, type: other }],
        otherKey,
      );
      await waitFor(async () => {
        const { root } = await client.panels.retrieve(key);
        expect(panel.findTabByType(root, tabType)).toBeDefined();
      });
    });
  });
};
