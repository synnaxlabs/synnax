// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type PropsWithChildren } from "react";
import { describe, expect, it } from "vitest";

import { Schematic } from "@/feature/schematic";
import { Navigate } from "@/feature/schematic/navigate";
import {
  client,
  createPreloadedState,
  createSchematic,
  testProjectKey,
} from "@/feature/schematic/testutil";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";
import {
  createConsoleWrapper,
  resolveFocusedTab,
  resolvePendingOpen,
  type TestStore,
} from "@/testutil";

interface RenderNavigateParams {
  configs?: Record<string, schematic.NodeConfig>;
  /** The names of the nodes, by node key. */
  names?: Record<string, string>;
  editable?: boolean;
}

/** Renders the hook under the tab registry that knows the project of a schematic. */
const renderNavigateHook = async ({
  configs = {},
  names = {},
  editable = false,
}: RenderNavigateParams) => {
  const source = await createSchematic({
    nodes: Object.entries(configs).map(([key, config]) => ({
      key,
      name: names[key],
      position: { x: 0, y: 0 },
      config,
    })),
  });
  const { wrapper, store } = await createConsoleWrapper({
    client,
    preloadedState: createPreloadedState(source.key, { editable }),
  });
  const withTabs = ({ children }: PropsWithChildren) =>
    createElement(
      wrapper,
      null,
      createElement(Panel.RendererContext, { value: Schematic.TABS }, children),
    );
  const hook = renderHook(
    () => ({
      handler: Navigate.useHandleNodeClick(source.key),
      notifications: Status.useNotifications(),
    }),
    { wrapper: withTabs },
  );
  store.dispatch(Session.Project.select(await testProjectKey()));
  await act(async () => {
    await client.schematics.retrieve(source.key);
  });
  return { source, store, ...hook };
};

const offPageConfig = (
  page: schematic.Page | undefined,
  overrides: Record<string, unknown> = {},
): schematic.NodeConfig =>
  schematic.offPageReferenceNodeConfigZ.parse({
    variant: "off_page_reference",
    page,
    ...overrides,
  });

const expectNavigatedTo = async (
  store: TestStore,
  target: { key: string },
): Promise<void> => {
  const tab = await resolveFocusedTab(
    store,
    client,
    (t) => t.variant === "resource" && t.resource.key === target.key,
  );
  if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
  expect(tab.resource.key).toBe(target.key);
};

const expectNotOpened = async (store: TestStore, key: string): Promise<void> => {
  const panelKey = Session.Panel.selectSelected(store.getState());
  if (panelKey == null) return;
  const doc = await client.panels.retrieve(panelKey);
  expect(panel.findTabByResource(doc.root, schematic.resourceID(key))).toBeUndefined();
};

describe("Navigate.useHandleNodeClick", () => {
  const args = async () => ({
    project: await testProjectKey(),
    name: uniqueName("target"),
  });

  it.each<{ type: schematic.Page["type"]; create: () => Promise<{ key: string }> }>([
    { type: "schematic", create: createSchematic },
    {
      type: "lineplot",
      create: async () => await client.linePlots.create(await args()),
    },
    { type: "log", create: async () => await client.logs.create(await args()) },
    { type: "table", create: async () => await client.tables.create(await args()) },
  ])("navigates to a referenced $type on double click", async ({ type, create }) => {
    const target = await create();
    const { result, store } = await renderNavigateHook({
      configs: { n1: offPageConfig({ type, key: target.key }) },
    });
    act(() => result.current.handler("n1", true));
    await expectNavigatedTo(store, target);
  });

  it("selects the project of a page that moved to another project first", async () => {
    const target = await createSchematic({ name: uniqueName("target") });
    const { result, store } = await renderNavigateHook({
      configs: { n1: offPageConfig({ type: "schematic", key: target.key }) },
    });
    const other = await client.projects.create({ name: uniqueName("project") });
    await act(async () => {
      await client.schematics.dispatch(
        target.key,
        schematic.set({ path: ["project"], value: other.key }),
      );
    });
    act(() => result.current.handler("n1", true));
    expect(await resolvePendingOpen(store)).toEqual({
      project: other.key,
      resource: schematic.resourceID(target.key),
    });
    expect(Session.Project.selectSelected(store.getState())).toEqual(other.key);
    // A tab here would link the panel of the old project to the page.
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
  });

  it("ignores single clicks when double-click navigation is the default", async () => {
    const target = await createSchematic({ name: uniqueName("target") });
    const control = await createSchematic({ name: uniqueName("control") });
    const { result, store } = await renderNavigateHook({
      configs: {
        n1: offPageConfig({ type: "schematic", key: target.key }),
        ctl: offPageConfig({ type: "schematic", key: control.key }),
      },
    });
    act(() => result.current.handler("n1", false));
    act(() => result.current.handler("ctl", true));
    await expectNavigatedTo(store, control);
    await expectNotOpened(store, target.key);
  });

  it("navigates on single click when dblClickNav is disabled", async () => {
    const target = await createSchematic({ name: uniqueName("target") });
    const { result, store } = await renderNavigateHook({
      configs: {
        n1: offPageConfig(
          { type: "schematic", key: target.key },
          { doubleClickNavigationDisabled: true },
        ),
      },
    });
    act(() => result.current.handler("n1", false));
    await expectNavigatedTo(store, target);
  });

  it("does not navigate while the schematic is editable", async () => {
    const target = await createSchematic({ name: uniqueName("target") });
    const control = await createSchematic({ name: uniqueName("control") });
    const { source, result, store } = await renderNavigateHook({
      configs: {
        n1: offPageConfig({ type: "schematic", key: target.key }),
        ctl: offPageConfig({ type: "schematic", key: control.key }),
      },
      editable: true,
    });
    act(() => result.current.handler("n1", true));
    act(() => {
      store.dispatch(
        Session.Schematic.setEditable({ key: source.key, editable: false }),
      );
    });
    act(() => result.current.handler("ctl", true));
    await expectNavigatedTo(store, control);
    await expectNotOpened(store, target.key);
  });

  it("ignores nodes that are not off-page references", async () => {
    const target = await createSchematic({ name: uniqueName("target") });
    const control = await createSchematic({ name: uniqueName("control") });
    const { result, store } = await renderNavigateHook({
      configs: {
        n1: schematic.symbolNodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
        }),
        ctl: offPageConfig({ type: "schematic", key: control.key }),
      },
    });
    act(() => result.current.handler("n1", true));
    act(() => result.current.handler("ctl", true));
    await expectNavigatedTo(store, control);
    await expectNotOpened(store, target.key);
  });

  it("ignores references with an empty page", async () => {
    const control = await createSchematic({ name: uniqueName("control") });
    const { result, store } = await renderNavigateHook({
      configs: {
        n1: offPageConfig(undefined),
        ctl: offPageConfig({ type: "schematic", key: control.key }),
      },
    });
    act(() => result.current.handler("n1", true));
    act(() => result.current.handler("ctl", true));
    await expectNavigatedTo(store, control);
    expect(
      result.current.notifications.statuses.filter((st) => st.variant === "error"),
    ).toHaveLength(0);
  });

  it("raises an error status naming the reference when the target is missing", async () => {
    const { result } = await renderNavigateHook({
      configs: { n1: offPageConfig({ type: "schematic", key: uuid.create() }) },
      names: { n1: "Target Ref" },
    });
    act(() => result.current.handler("n1", true));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.some(
          (st) =>
            st.variant === "error" &&
            st.name === "Target Ref" &&
            st.message === "Failed to open schematic",
        ),
      ).toBe(true),
    );
  });

  it("raises an error status naming the page type when a typed target is missing", async () => {
    const { result } = await renderNavigateHook({
      configs: { n1: offPageConfig({ type: "lineplot", key: uuid.create() }) },
      names: { n1: "Target Ref" },
    });
    act(() => result.current.handler("n1", true));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.some(
          (st) =>
            st.variant === "error" &&
            st.name === "Target Ref" &&
            st.message === "Failed to open line plot",
        ),
      ).toBe(true),
    );
  });

  it("names the kind of the symbol when the reference has no name", async () => {
    const { result } = await renderNavigateHook({
      configs: { n1: offPageConfig({ type: "table", key: uuid.create() }) },
    });
    act(() => result.current.handler("n1", true));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.some(
          (st) =>
            st.variant === "error" &&
            st.name === "Off page" &&
            st.message === "Failed to open table",
        ),
      ).toBe(true),
    );
  });
});
