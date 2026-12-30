// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, project, ranger, type Synnax } from "@synnaxlabs/client";
import {
  type BuiltinRole,
  createTestClient,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Session } from "@/session";
import {
  createTestClientWithGrants,
  resolveFocusedTab,
  waitForFocusedTab,
} from "@/testutil";

const client = createTestClient();

const createRangeID = async () => {
  const { key } = await createTestRange(client, { name: uniqueName("range") });
  return ranger.resourceID(key);
};
const roles = new RoleClients(client);

let projectKey: string | undefined;
const testProject = async (): Promise<string> =>
  (projectKey ??= (await client.projects.create({ name: uniqueName("project") })).key);

const viewLeaf = (key: string, type: string): panel.New["root"] => ({
  variant: "leaf",
  tabs: [{ variant: "view", key, type }],
});

// A node key no tree in these specs reaches: the root's own children stop at 3.
const STALE_LEAF = 99;

const DRAFT = { name: "Drafted" };

const withIconTab =
  (Base: FC<PropsWithChildren>): FC<PropsWithChildren> =>
  ({ children }) =>
    createElement(
      Base,
      null,
      createElement(
        Panel.RendererContext,
        {
          value: {
            created: {
              title: "Created",
              Content: () => null,
              Name: () => null,
              Icon: () => null,
              iconKey: "valve",
            },
          },
        },
        children,
      ),
    );

const leafTabs = (root: panel.Node): panel.Tab[] => {
  if (root.variant !== "leaf") throw new Error("expected a single-leaf root");
  return root.tabs;
};

// Renders useOpenTab in the wrapper and opens a tab with the args.
const openTab = async (
  wrapper: FC<PropsWithChildren>,
  ...args: Parameters<Panel.OpenTab>
): Promise<void> => {
  const { result } = renderHook(() => Panel.useOpenTab(), { wrapper });
  await act(async () => {
    result.current(...args);
  });
};

describe("Panel.useOpenTab", () => {
  describe("inserting into an existing panel", () => {
    it("inserts the tab into the scoped panel on the Core and focuses it", async () => {
      const existing = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      await primePanel(wrapper, existing.key);
      const newTabKey = uuid.create();
      await openTab(wrapper, { variant: "view", key: newTabKey, type: "added" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(panel.findTab(doc.root, newTabKey)).toBeDefined();
      });
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(newTabKey),
      );
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(2);
    });

    it("inserts into the session-selected panel when no panel scope is present", async () => {
      const existing = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
      const { wrapper, store } = await createPanelWrapper({ client });
      store.dispatch(
        Session.Panel.select({ key: existing.key, windowKey: MAIN_WINDOW }),
      );
      await primePanel(wrapper, existing.key);
      const newTabKey = uuid.create();
      await openTab(wrapper, { variant: "view", key: newTabKey, type: "added" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(panel.findTab(doc.root, newTabKey)).toBeDefined();
      });
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(newTabKey),
      );
    });

    it("prefers the surrounding panel scope over the session-selected panel", async () => {
      const scoped = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
      const selected = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: scoped.key,
      });
      store.dispatch(
        Session.Panel.select({ key: selected.key, windowKey: MAIN_WINDOW }),
      );
      await primePanel(wrapper, scoped.key);
      await primePanel(wrapper, selected.key);
      const newTabKey = uuid.create();
      await openTab(wrapper, { variant: "view", key: newTabKey, type: "added" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(scoped.key);
        expect(panel.findTab(doc.root, newTabKey)).toBeDefined();
      });
      const selectedDoc = await client.panels.retrieve(selected.key);
      expect(panel.findTab(selectedDoc.root, newTabKey)).toBeUndefined();
    });

    it("focuses the existing tab when the resource already backs one", async () => {
      const seedTabKey = uuid.create();
      const resource = await createRangeID();
      const existing = await createServerPanel(client, {
        variant: "leaf",
        tabs: [{ variant: "resource", key: seedTabKey, resource }],
      });
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      await primePanel(wrapper, existing.key);
      await openTab(wrapper, { variant: "resource", key: uuid.create(), resource });
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(seedTabKey),
      );
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(1);
    });

    it("opens a new tab beside the surrounding one when the params omit a key", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(client, viewLeaf(seedTabKey, "seed"));
      const { wrapper } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey: seedTabKey,
      });
      await primePanel(wrapper, existing.key);
      await openTab(wrapper, { variant: "view", type: "added" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(leafTabs(doc.root)).toHaveLength(2);
      });
      const doc = await client.panels.retrieve(existing.key);
      const seed = panel.findTab(doc.root, seedTabKey);
      if (seed == null || seed.variant !== "view") throw new Error("seed tab missing");
      expect(seed.type).toBe("seed");
    });

    it("replaces the tab in place when the params carry that tab's key", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(client, viewLeaf(seedTabKey, "seed"));
      const { wrapper } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey: seedTabKey,
      });
      await primePanel(wrapper, existing.key);
      await openTab(wrapper, { variant: "view", key: seedTabKey, type: "replaced" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        const tab = panel.findTab(doc.root, seedTabKey);
        if (tab == null || tab.variant !== "view")
          throw new Error("tab not replaced yet");
        expect(tab.type).toBe("replaced");
      });
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(1);
    });

    it("focuses the existing view when a singleton view of the same type is reopened", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(
        client,
        viewLeaf(seedTabKey, "range_explorer"),
      );
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      await primePanel(wrapper, existing.key);
      await openTab(
        wrapper,
        { variant: "view", type: "range_explorer" },
        { singleton: true },
      );
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(seedTabKey),
      );
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(1);
    });

    it("focuses the first tab that matches focus instead of opening one", async () => {
      const otherTabKey = uuid.create();
      const matchTabKey = uuid.create();
      const existing = await createServerPanel(client, {
        variant: "leaf",
        tabs: [
          { variant: "view", key: otherTabKey, type: "other" },
          { variant: "view", key: matchTabKey, type: "match" },
        ],
      });
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey: otherTabKey,
      });
      await primePanel(wrapper, existing.key);
      await openTab(
        wrapper,
        { variant: "view", type: "range_explorer" },
        { focus: (tab) => tab.variant === "view" && tab.type === "match" },
      );
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(matchTabKey),
      );
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(2);
    });

    it("focuses a new keyless resource tab opened beside the current tab", async () => {
      const curTabKey = uuid.create();
      const existing = await createServerPanel(client, viewLeaf(curTabKey, "current"));
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey: curTabKey,
      });
      await primePanel(wrapper, existing.key);
      const resource = await createRangeID();
      await openTab(wrapper, { variant: "resource", resource });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(leafTabs(doc.root)).toHaveLength(2);
      });
      const doc = await client.panels.retrieve(existing.key);
      const resourceTab = leafTabs(doc.root).find((t) => t.variant === "resource");
      if (resourceTab == null) throw new Error("resource tab missing");
      await waitFor(() =>
        expect(
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
        ).toBe(resourceTab.key),
      );
    });

    it("splits the placed leaf and puts the tab in the half the split creates", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(client, viewLeaf(seedTabKey, "seed"));
      const { wrapper } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      await primePanel(wrapper, existing.key);
      const newTabKey = uuid.create();
      await openTab(
        wrapper,
        { variant: "view", key: newTabKey, type: "dropped" },
        { placement: { leaf: panel.ROOT_NODE_KEY, location: "left" } },
      );
      await waitFor(async () => {
        const { root } = await client.panels.retrieve(existing.key);
        if (root.variant !== "split") throw new Error("root did not split");
        expect(panel.findTab(root.first, newTabKey)).toBeDefined();
        expect(panel.findTab(root.last, seedTabKey)).toBeDefined();
      });
    });

    it("falls back to an unplaced open when the placed leaf is gone", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(client, viewLeaf(seedTabKey, "seed"));
      const { wrapper } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      await primePanel(wrapper, existing.key);
      const newTabKey = uuid.create();
      await openTab(
        wrapper,
        { variant: "view", key: newTabKey, type: "dropped" },
        { placement: { leaf: STALE_LEAF, location: "left" } },
      );
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(panel.findTab(doc.root, newTabKey)).toBeDefined();
      });
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root)).toHaveLength(2);
    });

    it("opens a second view of the same type when singleton is not set", async () => {
      const seedTabKey = uuid.create();
      const existing = await createServerPanel(
        client,
        viewLeaf(seedTabKey, "range_explorer"),
      );
      const { wrapper } = await createPanelWrapper({
        client,
        panelKey: existing.key,
        tabKey: seedTabKey,
      });
      await primePanel(wrapper, existing.key);
      await openTab(wrapper, { variant: "view", type: "range_explorer" });
      await waitFor(async () => {
        const doc = await client.panels.retrieve(existing.key);
        expect(leafTabs(doc.root)).toHaveLength(2);
      });
    });
  });

  describe("flashing the tab in focus", () => {
    const RESOURCE_TAB = uuid.create();
    const VIEW_TAB = uuid.create();

    // Two controls that open tabs in a panel with a resource tab and a view tab.
    const setup = async (focused: panel.TabKey) => {
      const resource = await createRangeID();
      const existing = await createServerPanel(client, {
        variant: "leaf",
        tabs: [
          { variant: "resource", key: RESOURCE_TAB, resource },
          { variant: "view", key: VIEW_TAB, type: "other" },
        ],
      });
      const { wrapper, store } = await createPanelWrapper({
        client,
        panelKey: existing.key,
      });
      store.dispatch(
        Session.Panel.select({ key: existing.key, windowKey: MAIN_WINDOW }),
      );
      store.dispatch(
        Session.Panel.internalSelectTab({
          windowKey: MAIN_WINDOW,
          key: existing.key,
          tabKey: focused,
          otherTabKeys: [RESOURCE_TAB, VIEW_TAB],
        }),
      );
      await primePanel(wrapper, existing.key);
      const { result } = renderHook(
        () => ({ first: Panel.useOpenTab(), second: Panel.useOpenTab() }),
        { wrapper },
      );
      return {
        store,
        controls: result.current,
        open: { variant: "resource", resource } satisfies panel.NewTab,
        flashing: () =>
          Session.Panel.selectActiveWindow(store.getState())?.state.flashing?.tabKey,
        focus: () =>
          Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0],
      };
    };

    it("flashes the tab when the resource is already in focus", async () => {
      const { controls, open, flashing } = await setup(RESOURCE_TAB);
      act(() => controls.first(open));
      expect(flashing()).toBe(RESOURCE_TAB);
    });

    it("flashes the tab that matches focus", async () => {
      const { controls, flashing } = await setup(VIEW_TAB);
      act(() =>
        controls.first(
          { variant: "view", type: "added" },
          { focus: (tab) => tab.key === VIEW_TAB },
        ),
      );
      expect(flashing()).toBe(VIEW_TAB);
    });

    it("does not flash a tab that the open brings to the front", async () => {
      const { controls, open, flashing, focus } = await setup(VIEW_TAB);
      act(() => controls.first(open));
      expect(focus()).toBe(RESOURCE_TAB);
      expect(flashing()).toBeUndefined();
    });

    it("does not flash a new tab", async () => {
      const { controls, flashing, focus } = await setup(VIEW_TAB);
      act(() => controls.first({ variant: "view", type: "added" }));
      expect(focus()).not.toBe(VIEW_TAB);
      expect(flashing()).toBeUndefined();
    });

    it("does not flash the tab in focus when its content is replaced", async () => {
      const { controls, flashing, focus } = await setup(VIEW_TAB);
      act(() => controls.first({ variant: "view", key: VIEW_TAB, type: "replaced" }));
      expect(focus()).toBe(VIEW_TAB);
      expect(flashing()).toBeUndefined();
    });

    it("does not flash a tab of a panel that the window does not show", async () => {
      const { store, controls, open, flashing } = await setup(RESOURCE_TAB);
      store.dispatch(
        Session.Panel.select({ key: uuid.create(), windowKey: MAIN_WINDOW }),
      );
      act(() => controls.first(open));
      expect(flashing()).toBeUndefined();
    });

    it("does not flash on the second click of a double click", async () => {
      const { controls, open, flashing, focus } = await setup(VIEW_TAB);
      act(() => controls.first(open));
      act(() => controls.first(open));
      expect(focus()).toBe(RESOURCE_TAB);
      expect(flashing()).toBeUndefined();
      act(() => controls.second(open));
      expect(flashing()).toBe(RESOURCE_TAB);
    });

    it("flashes on a later click of the control that opened the tab", async () => {
      const { controls, open, flashing } = await setup(VIEW_TAB);
      act(() => controls.first(open));
      const later = TimeStamp.now().add(TimeSpan.seconds(1));
      const now = vi.spyOn(TimeStamp, "now").mockReturnValue(later);
      onTestFinished(() => now.mockRestore());
      act(() => controls.first(open));
      expect(flashing()).toBe(RESOURCE_TAB);
    });
  });

  describe("creating a new panel", () => {
    it("creates a panel on the Core seeding the opened tab", async () => {
      const { wrapper, store } = await createPanelWrapper({ client });
      const tabKey = uuid.create();
      await openTab(wrapper, { variant: "view", key: tabKey, type: "created" });
      const tab = await resolveFocusedTab(store, client, (t) => t.key === tabKey);
      expect(tab.variant).toBe("view");
      const panelKey = Session.Panel.selectSelected(store.getState());
      if (panelKey == null) throw new Error("no panel selected after create");
      const doc = await client.panels.retrieve(panelKey);
      expect(doc.name).toBe("New panel");
      expect(panel.findTab(doc.root, tabKey)).toBeDefined();
    });

    it("gives the panel the icon registered for the tab's type", async () => {
      const { wrapper, store } = await createPanelWrapper({ client });
      const { result } = renderHook(() => Panel.useOpenTab(), {
        wrapper: withIconTab(wrapper),
      });
      await act(async () => {
        result.current({ variant: "view", key: uuid.create(), type: "created" });
      });
      await waitForFocusedTab(store);
      const panelKey = Session.Panel.selectSelected(store.getState());
      if (panelKey == null) throw new Error("no panel selected after create");
      await waitFor(async () =>
        expect((await client.panels.retrieve(panelKey)).icon).toBe("valve"),
      );
    });

    it("selects the new panel and focuses the seeded tab in the session", async () => {
      const { wrapper, store } = await createPanelWrapper({ client });
      const tabKey = uuid.create();
      await openTab(wrapper, { variant: "view", key: tabKey, type: "created" });
      const focused = await waitForFocusedTab(store);
      expect(focused).toBe(tabKey);
      expect(Session.Panel.selectSelected(store.getState())).toBeDefined();
    });
  });

  describe("opening in a draft", () => {
    const setup = async () => {
      const me = (await client.users.current.retrieve()).key;
      const proj = await testProject();
      const shared = await client.panels.create({
        name: uniqueName("shared"),
        root: viewLeaf(uuid.create(), "other"),
        project: proj,
      });
      const { wrapper, store } = await createPanelWrapper({
        client,
        project: proj,
        panelKey: shared.key,
      });
      // Stands in for the strip, which keeps the list live.
      const visible = client.panels.watch({ where: panel.visibleTo(proj, me) });
      onTestFinished(visible.onChange(() => {}));
      await visible.retrieve();
      return { me, proj, shared, wrapper, store };
    };
    const selected = (store: Awaited<ReturnType<typeof setup>>["store"]) => {
      const key = Session.Panel.selectSelected(store.getState());
      if (key == null) throw new Error("no panel selected");
      return key;
    };

    it("creates a named draft of the user when the selected panel is shared", async () => {
      const { me, shared, wrapper, store } = await setup();
      const tabKey = uuid.create();
      await openTab(
        wrapper,
        { variant: "view", key: tabKey, type: "drafted" },
        { draft: DRAFT },
      );
      await waitFor(() => expect(selected(store)).not.toBe(shared.key));
      const draft = await client.panels.retrieve(selected(store));
      expect(draft).toMatchObject({ owner: me, ...DRAFT });
      expect(panel.findTab(draft.root, tabKey)).toBeDefined();
      const after = await client.panels.retrieve(shared.key);
      expect(panel.findTab(after.root, tabKey)).toBeUndefined();
    });

    it("opens in the selected panel when it is a draft of the user", async () => {
      const { me, proj } = await setup();
      const draft = await client.panels.create({
        name: uniqueName("draft"),
        root: viewLeaf(uuid.create(), "other"),
        project: proj,
        owner: me,
      });
      const { wrapper, store } = await createPanelWrapper({
        client,
        project: proj,
        panelKey: draft.key,
      });
      await primePanel(wrapper, draft.key);
      const tabKey = uuid.create();
      await openTab(
        wrapper,
        { variant: "view", key: tabKey, type: "drafted" },
        { draft: DRAFT },
      );
      await waitFor(async () => {
        const doc = await client.panels.retrieve(draft.key);
        expect(panel.findTab(doc.root, tabKey)).toBeDefined();
      });
      expect(selected(store)).toBe(draft.key);
    });

    it("selects the draft that already holds a singleton view, with no flash", async () => {
      const { me, proj, shared, wrapper, store } = await setup();
      const viewKey = uuid.create();
      const draft = await client.panels.create({
        name: uniqueName("draft"),
        root: viewLeaf(viewKey, "single"),
        project: proj,
        owner: me,
      });
      await primePanel(wrapper, draft.key);
      store.dispatch(
        Session.Panel.internalSelectTab({
          windowKey: MAIN_WINDOW,
          key: draft.key,
          tabKey: viewKey,
          otherTabKeys: [viewKey],
        }),
      );
      await openTab(
        wrapper,
        { variant: "view", type: "single" },
        { singleton: true, draft: DRAFT },
      );
      await waitFor(() => expect(selected(store)).toBe(draft.key));
      const { flashing } = Session.Panel.selectActiveWindow(store.getState())!.state;
      expect(flashing).toBeUndefined();
      const doc = await client.panels.retrieve(draft.key);
      expect(leafTabs(doc.root).map(({ key }) => key)).toEqual([viewKey]);
      expect((await client.panels.retrieve(shared.key)).root).toEqual(shared.root);
    });
  });
});

describe("Panel.useOpenTabs", () => {
  it("splits the placed leaf once and fills the new half with the whole batch", async () => {
    const seedTabKey = uuid.create();
    const existing = await createServerPanel(client, viewLeaf(seedTabKey, "seed"));
    const { wrapper } = await createPanelWrapper({ client, panelKey: existing.key });
    await primePanel(wrapper, existing.key);
    const { result } = renderHook(() => Panel.useOpenTabs(), { wrapper });
    const keys = [uuid.create(), uuid.create(), uuid.create()];
    await act(async () => {
      result.current(
        keys.map((key) => ({ variant: "view", key, type: "dropped" })),
        { placement: { leaf: panel.ROOT_NODE_KEY, location: "left" } },
      );
    });
    await waitFor(async () => {
      const { root } = await client.panels.retrieve(existing.key);
      if (root.variant !== "split") throw new Error("root did not split");
      expect(leafTabs(root.first).map((t) => t.key)).toEqual(keys);
      expect(leafTabs(root.last).map((t) => t.key)).toEqual([seedTabKey]);
    });
  });

  it("opens the rest of the batch when one tab's resource is already open", async () => {
    const seedTabKey = uuid.create();
    const resource = await createRangeID();
    const existing = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "resource", key: seedTabKey, resource }],
    });
    const { wrapper } = await createPanelWrapper({ client, panelKey: existing.key });
    await primePanel(wrapper, existing.key);
    const { result } = renderHook(() => Panel.useOpenTabs(), { wrapper });
    const freshKey = uuid.create();
    await act(async () => {
      result.current([
        { variant: "resource", key: uuid.create(), resource },
        { variant: "view", key: freshKey, type: "added" },
      ]);
    });
    await waitFor(async () => {
      const doc = await client.panels.retrieve(existing.key);
      expect(leafTabs(doc.root).map((t) => t.key)).toEqual([seedTabKey, freshKey]);
    });
  });

  // Focus follows the last requested tab. When that tab is a duplicate the reducer
  // skips it, so focus has to resolve to the tab already holding the resource.
  it("focuses the tab already holding the resource when the batch ends on a duplicate", async () => {
    const seedTabKey = uuid.create();
    const resource = await createRangeID();
    const existing = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "resource", key: seedTabKey, resource }],
    });
    const { wrapper, store } = await createPanelWrapper({
      client,
      panelKey: existing.key,
    });
    await primePanel(wrapper, existing.key);
    const { result } = renderHook(() => Panel.useOpenTabs(), { wrapper });
    await act(async () => {
      result.current([
        { variant: "view", key: uuid.create(), type: "added" },
        { variant: "resource", key: uuid.create(), resource },
      ]);
    });
    await waitFor(() =>
      expect(Session.Panel.selectSelectedTabs(store.getState(), existing.key)[0]).toBe(
        seedTabKey,
      ),
    );
  });
});

describe("Panel.useCanOpenTab", () => {
  const renderCan = async (as: Synnax, panelKey?: panel.Key) => {
    const { wrapper } = await createPanelWrapper({
      client: as,
      project: await testProject(),
      panelKey,
    });
    if (panelKey != null) await primePanel(wrapper, panelKey);
    return renderHook(
      () => ({
        open: Panel.useCanOpenTab(),
        edit: Panel.useCanEditActive(),
      }),
      { wrapper },
    );
  };

  it.each<BuiltinRole>(["Viewer", "Operator"])(
    "should refuse both to a %s",
    async (role) => {
      const existing = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
      const { result } = await renderCan(await roles.get(role), existing.key);
      await waitFor(() => expect(result.current.open).toBe(false));
      expect(result.current.edit).toBe(false);
    },
  );

  it.each<BuiltinRole>(["Viewer", "Operator"])(
    "should allow both on a draft of a %s",
    async (role) => {
      const as = await roles.get(role);
      const me = (await as.users.current.retrieve()).key;
      const draft = await as.panels.create({
        name: uniqueName("draft"),
        root: viewLeaf(uuid.create(), "seed"),
        project: await testProject(),
        owner: me,
      });
      const { result } = await renderCan(as, draft.key);
      await waitFor(() => expect(result.current.edit).toBe(true));
      expect(result.current.open).toBe(true);
    },
  );

  it("should allow both for an engineer", async () => {
    const existing = await createServerPanel(client, viewLeaf(uuid.create(), "seed"));
    const { result } = await renderCan(await roles.get("Engineer"), existing.key);
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.edit).toBe(true);
  });

  it("should fall back to the create grant when no panel is in scope", async () => {
    const creator = await createTestClientWithGrants(client, {
      retrieve: [panel.TYPE_RESOURCE_ID, project.TYPE_RESOURCE_ID],
      create: [panel.TYPE_RESOURCE_ID],
    });
    const { result } = await renderCan(creator);
    await waitFor(() => expect(result.current.open).toBe(true));
    expect(result.current.edit).toBe(false);
  });
});
