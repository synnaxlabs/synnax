// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, panel, project, type resource, user } from "@synnaxlabs/client";
import {
  createPanelProject,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { map, TimeSpan, uuid } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  type RenderResult,
  waitFor,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { assert, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Errors } from "@/errors";
import { Mosaic } from "@/mosaic";
import { Panel } from "@/panel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();
// writer is a second connected client used to emit changes the wrapper client
// must pick up through the action channel.
const writer = createTestClient();

// Every panel here shares one throwaway project.
let defaultProject: project.Key;
beforeAll(async () => {
  defaultProject = await createPanelProject(client);
});

const ROUND_TRIP = { timeout: 5000 };

const resourceID = (): resource.ID => ({ type: "lineplot", key: uuid.create() });

const resourceTab = (): panel.Tab => ({
  variant: "resource",
  key: uuid.create(),
  resource: resourceID(),
});

const viewTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "docs",
});

const selectorTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "selector",
});

const createPlots = async (tabs: panel.Tab[]): Promise<void> => {
  for (const tab of tabs)
    if (tab.variant === "resource")
      await client.lineplots.create({
        key: tab.resource.key,
        name: `mosaic-${tab.resource.key}`,
        project: defaultProject,
      });
};

const createPanel = async (...tabs: panel.Tab[]): Promise<panel.Panel> => {
  await createPlots(tabs);
  const created = await client.panels.create({
    name: `mosaic-${uuid.create()}`,
    project: defaultProject,
  });
  if (tabs.length > 0)
    await client.panels.dispatch(
      created.key,
      tabs.map((tab) =>
        panel.insertTabs({ tabs: [tab], targetLeaf: panel.ROOT_NODE_KEY }),
      ),
    );
  return created;
};

// contentText is what the probe displays for a tab, so specs can find a tab's content
// the way an operator would: by its visible text.
const contentText = (tab: panel.Tab): string => {
  if (tab.variant === "resource") return `${tab.resource.type}:${tab.resource.key}`;
  if (tab.type === "selector") return `empty:${tab.key}`;
  return `${tab.type}:${tab.key}`;
};

interface Recorded {
  type: string;
  resource: resource.ID | null;
}

// records captures what each tab's content probe resolved from the tab scope, so specs
// can assert content for tabs rendered into detached portals (not in the document).
const records = new Map<string, Recorded>();

// ResourceContentProbe reads a resource tab's resource ID from the surrounding tab
// scope, records it, and renders the visible content text.
const ResourceContentProbe = (): ReactElement => {
  const tabKey = Panel.useTabKey();
  const type = Panel.useTabType({});
  const resource = Panel.useTabResource({});
  records.set(tabKey, { type, resource });
  return <div>{`${resource.type}:${resource.key}`}</div>;
};

// ViewContentProbe reads a view tab's type from the surrounding tab scope, records it,
// and renders the visible content text.
const ViewContentProbe = (): ReactElement => {
  const tabKey = Panel.useTabKey();
  const type = Panel.useTabType({});
  records.set(tabKey, { type, resource: null });
  const text = type === "selector" ? `empty:${tabKey}` : `${type}:${tabKey}`;
  return <div>{text}</div>;
};

// TabContentProbe dispatches on the tab's variant before touching variant-specific
// selectors, mirroring how production renderers consume the tab scope: only a
// resource renderer reads the resource.
const TabContentProbe = (): ReactElement => {
  const variant = Panel.useTabVariant({});
  if (variant === "resource") return <ResourceContentProbe />;
  return <ViewContentProbe />;
};

// TabNameProbe reads its tab's type from the surrounding tab scope and renders a name,
// exercising the scope-based name delivery.
const TabNameProbe = (): ReactElement => {
  const type = Panel.useTabType({});
  return <span>{`name:${type}`}</span>;
};

// TabKeyNameProbe renders a per-tab clickable name from the tab key in scope, so
// gesture specs can target an individual tab's handle by its visible text.
const TabKeyNameProbe = (): ReactElement => {
  const tabKey = Panel.TabScope.use();
  return <span>{`name:${tabKey}`}</span>;
};

const children: Panel.MosaicProps["children"] = () => <TabContentProbe />;

// Bootstrap pre-warms the cache with the suspending hook alone, so the mosaic mounts
// against a cached document. Suspending inside Mosaic itself trips a React 19 dev-mode
// replay bug for hooks declared after the suspension point.
const Bootstrap = ({ panelKey }: { panelKey: panel.Key }): ReactElement => {
  Panel.useEnsure({ key: panelKey });
  return <p>loaded</p>;
};

describe("Panel.Mosaic", () => {
  let wrapper: FC<PropsWithChildren>;

  beforeEach(async () => {
    records.clear();
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const CREATE_TAB_BINDINGS = { [Panel.CREATE_TAB_COMMAND]: ["Mod+T"] };

  const renderMosaic = async ({
    panelKey,
    bindings = CREATE_TAB_BINDINGS,
    ...props
  }: Omit<Panel.MosaicProps, "children"> & {
    panelKey: panel.Key;
    bindings?: Record<string, string[]>;
  }): Promise<RenderResult> => {
    let bootstrap!: RenderResult;
    await act(async () => {
      bootstrap = render(
        <Errors.SuspenseBoundary loading={<p>loading</p>}>
          <Bootstrap panelKey={panelKey} />
        </Errors.SuspenseBoundary>,
        { wrapper },
      );
    });
    await waitFor(() => expect(bootstrap.getByText("loaded")).toBeTruthy());
    bootstrap.unmount();

    let utils!: RenderResult;
    await act(async () => {
      utils = render(
        <Errors.SuspenseBoundary loading={<div>loading</div>}>
          <Panel.Suspended panelKey={panelKey}>
            <Shortcut.Provider bindings={bindings}>
              <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
                <Panel.Mosaic {...props}>{children}</Panel.Mosaic>
              </Tooltip.Config>
            </Shortcut.Provider>
          </Panel.Suspended>
        </Errors.SuspenseBoundary>,
        { wrapper },
      );
    });
    return utils;
  };

  describe("rendering", () => {
    it("should render a tab's content read from the tab scope", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());
      expect(records.get(tab.key)?.resource).toEqual(
        tab.variant === "resource" ? tab.resource : null,
      );
    });

    it("should resolve each tab's content independently", async () => {
      const resource = resourceTab();
      const view = viewTab();
      const selector = selectorTab();
      const p = await createPanel(resource, view, selector);
      const utils = await renderMosaic({ panelKey: p.key });
      // Only the selected tab's content is attached to the document; the
      // others render into detached portals and are asserted via the probe.
      await waitFor(() => expect(utils.getByText(contentText(resource))).toBeTruthy());

      expect(records.get(resource.key)?.type).toEqual("lineplot");
      expect(records.get(view.key)?.type).toEqual("docs");
      expect(records.get(view.key)?.resource).toBeNull();
      expect(records.get(selector.key)?.type).toEqual("selector");
    });

    it("should render tab names from the tab scope", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const tabName: Panel.MosaicProps["tabName"] = () => <TabNameProbe />;
      const utils = await renderMosaic({ panelKey: p.key, tabName });
      await waitFor(() => expect(utils.getByText("name:lineplot")).toBeTruthy());
    });
  });

  // tabEl finds a tab's strip handle by its data-tab-key attribute.
  const tabEl = (utils: RenderResult, key: string): HTMLElement => {
    const el = utils.container.querySelector<HTMLElement>(`[data-tab-key="${key}"]`);
    assert(el != null, `tab ${key} not found`);
    return el;
  };

  const isTabSelected = (utils: RenderResult, key: string): boolean =>
    tabEl(utils, key).getAttribute("aria-selected") === "true";

  const isTabFocused = (utils: RenderResult, key: string): boolean =>
    tabEl(utils, key).classList.contains("lyra--alt-color");

  // splitPanel arranges the four tabs into two leaves: [a1, a2] on the left and
  // [b1, b2] on the right.
  const splitPanel = async (
    a1: panel.Tab,
    a2: panel.Tab,
    b1: panel.Tab,
    b2: panel.Tab,
  ): Promise<panel.Panel> => {
    const p = await createPanel(a1, a2, b1, b2);
    await client.panels.dispatch(p.key, [
      panel.moveTab({
        key: b1.key,
        targetLeaf: panel.ROOT_NODE_KEY,
        location: "right",
      }),
    ]);
    await client.panels.dispatch(p.key, [
      panel.moveTab({
        key: b2.key,
        targetLeaf: panel.childNodeKey(panel.ROOT_NODE_KEY, "last"),
      }),
    ]);
    return p;
  };

  describe("selection", () => {
    it("should select the tab named in selected", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [b.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b))).toBeTruthy());
      expect(utils.queryByText(contentText(a))).toBeNull();
      expect(isTabSelected(utils, b.key)).toBe(true);
      expect(isTabSelected(utils, a.key)).toBe(false);
    });

    it("should select each leaf's own selected tab", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      // Both leaves show their own selected tab, so both are attached to the document.
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      expect(utils.getByText(contentText(a2))).toBeTruthy();
      expect(utils.queryByText(contentText(a1))).toBeNull();
      expect(utils.queryByText(contentText(b1))).toBeNull();
      expect(isTabSelected(utils, a2.key)).toBe(true);
      expect(isTabSelected(utils, b2.key)).toBe(true);
    });

    // A selection that disagrees with the tree happens only transiently, before the
    // owning window's reconcile lands. The leaf must still render content.
    it("should render a leaf's first tab when no selection is provided", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryByText(contentText(b))).toBeNull();
    });

    it("should render a leaf's first tab when selected names a vanished tab", async () => {
      const a = resourceTab();
      const removed = resourceTab();
      const p = await createPanel(a);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [removed.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
    });

    it("should render a leaf's first tab when none of its tabs is selected", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b1))).toBeTruthy());
      expect(isTabSelected(utils, a2.key)).toBe(true);
      expect(isTabSelected(utils, b2.key)).toBe(false);
    });
  });

  describe("focus", () => {
    it("should color only the first selected tab as focused", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      expect(isTabFocused(utils, a2.key)).toBe(true);
      expect(isTabFocused(utils, b2.key)).toBe(false);
      expect(isTabFocused(utils, a1.key)).toBe(false);
    });

    // Focus comes only from the supplied selection head: a leaf's fallback tab
    // renders content but must not be colored focused.
    it("should not focus a leaf's fallback tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(isTabFocused(utils, a.key)).toBe(false);
    });
  });

  describe("shortcut hints", () => {
    // The mosaic binds neither shortcut; the embedding app does. A hint that drifts
    // from the exported constant therefore advertises a key that does nothing.
    const hoverTooltip = async (el: HTMLElement): Promise<HTMLElement> => {
      await userEvent.hover(el);
      let tip!: HTMLElement;
      await waitFor(() => {
        const found = document.querySelector<HTMLElement>(".lyra-tooltip");
        if (found == null) throw new Error("tooltip did not open");
        tip = found;
      });
      return tip;
    };

    const createButtons = (utils: RenderResult): HTMLElement[] =>
      Array.from(
        utils.container.querySelectorAll<HTMLElement>(".pluto-panel-mosaic__create"),
      );

    it("should advertise create only on the leaf holding the focused tab", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a2.key, b2.key],
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      const [left, right] = createButtons(utils);

      // The right leaf's selected tab is not the selection head, so create would put
      // the new tab in the left leaf. Hinting the key here would point at the wrong
      // leaf, so the unfocused button opens no tooltip at all.
      await userEvent.hover(right);
      await expect(
        waitFor(
          () => {
            if (document.querySelector(".lyra-tooltip") == null)
              throw new Error("no tooltip yet");
          },
          { timeout: 500 },
        ),
      ).rejects.toThrow();
      await userEvent.unhover(right);

      const tip = await hoverTooltip(left);
      expect(tip.textContent?.toLowerCase()).toContain("t");
    });

    it("should open no create tooltip when the host binds no key to create", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [tab.key],
        bindings: {},
      });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());
      const [create] = createButtons(utils);
      await userEvent.hover(create);
      await expect(
        waitFor(
          () => {
            if (document.querySelector(".lyra-tooltip") == null)
              throw new Error("no tooltip yet");
          },
          { timeout: 500 },
        ),
      ).rejects.toThrow();
    });

    it("should advertise escape as the way out of focus mode", async () => {
      const tab = resourceTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key, overlaid: tab.key });
      const exit = utils.getByText("Exit focus").closest("button");
      if (exit == null) throw new Error("exit focus button did not render");
      const tip = await hoverTooltip(exit);
      // Control+L only enters focus mode now, so hinting it here would be a lie.
      expect(tip.textContent?.toLowerCase()).toContain("esc");
    });
  });

  describe("surgical re-renders", () => {
    // tabRenders counts how many times each tab's name rendered, so specs can assert
    // that a selection change re-renders none.
    const tabRenders = new Map<string, number>();
    const TabNameCounter = (): ReactElement => {
      const tabKey = Panel.TabScope.use();
      map.increment(tabRenders, tabKey);
      return <span>{`name:${tabKey}`}</span>;
    };
    const countingTabName: Panel.MosaicProps["tabName"] = () => <TabNameCounter />;
    const stableOnSelect = (): void => {};

    it("should re-render no tab name when the selection changes", async () => {
      tabRenders.clear();
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);

      const make = (selected: string[]): ReactElement => (
        <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
          <Errors.SuspenseBoundary loading={<div>loading</div>}>
            <Panel.Suspended panelKey={p.key}>
              <Panel.Mosaic
                selected={selected}
                onSelect={stableOnSelect}
                tabName={countingTabName}
              >
                {children}
              </Panel.Mosaic>
            </Panel.Suspended>
          </Errors.SuspenseBoundary>
        </Shortcut.Provider>
      );

      let bootstrap!: RenderResult;
      await act(async () => {
        bootstrap = render(
          <Errors.SuspenseBoundary loading={<p>loading</p>}>
            <Bootstrap panelKey={p.key} />
          </Errors.SuspenseBoundary>,
          { wrapper },
        );
      });
      await waitFor(() => expect(bootstrap.getByText("loaded")).toBeTruthy());
      bootstrap.unmount();

      let utils!: RenderResult;
      await act(async () => {
        utils = render(make([a2.key, b2.key]), { wrapper });
      });
      await waitFor(() => expect(utils.getByText(contentText(b2))).toBeTruthy());
      const baseline = new Map(tabRenders);
      expect(baseline.size).toBe(4);

      // A focus swap changes no leaf's selection, so no leaf re-renders.
      await act(async () => {
        utils.rerender(make([b2.key, a2.key]));
      });
      expect(tabRenders).toEqual(baseline);
      expect(isTabFocused(utils, b2.key)).toBe(true);
      expect(isTabFocused(utils, a2.key)).toBe(false);

      // A compiled tab reuses its name while the tabName prop is unchanged.
      await act(async () => {
        utils.rerender(make([b1.key, a2.key]));
      });
      await waitFor(() => expect(utils.getByText(contentText(b1))).toBeTruthy());
      expect(tabRenders).toEqual(baseline);
    });
  });

  describe("gestures", () => {
    it("should call onSelect when an unselected tab is clicked", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const onSelect = vi.fn();
      const tabName = vi.fn(() => <TabKeyNameProbe />);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a.key],
        onSelect,
        tabName,
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      await act(async () => {
        fireEvent.click(utils.getByText(`name:${b.key}`));
      });

      expect(onSelect).toHaveBeenCalledWith(b.key);
    });

    it("should call onSelect when a selected but unfocused tab is clicked", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const onSelect = vi.fn();
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a1.key, b1.key],
        onSelect,
      });
      await waitFor(() => expect(utils.getByText(contentText(a1))).toBeTruthy());
      expect(isTabSelected(utils, b1.key)).toBe(true);
      expect(isTabFocused(utils, b1.key)).toBe(false);

      await act(async () => {
        fireEvent.click(tabEl(utils, b1.key));
      });

      expect(onSelect).toHaveBeenCalledWith(b1.key);
    });

    it("should not call onSelect when the focused tab is clicked", async () => {
      const a1 = resourceTab();
      const a2 = resourceTab();
      const b1 = resourceTab();
      const b2 = resourceTab();
      const p = await splitPanel(a1, a2, b1, b2);
      const onSelect = vi.fn();
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [a1.key, b1.key],
        onSelect,
      });
      await waitFor(() => expect(utils.getByText(contentText(a1))).toBeTruthy());
      expect(isTabFocused(utils, a1.key)).toBe(true);

      await act(async () => {
        fireEvent.click(tabEl(utils, a1.key));
      });

      expect(onSelect).not.toHaveBeenCalled();
    });

    it("should remove a tab from the document when its close button is clicked", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      const closeButtons = utils.getAllByLabelText("Close");
      expect(closeButtons).toHaveLength(2);
      await act(async () => {
        fireEvent.click(closeButtons[0]);
      });

      // Closing the rendered tab falls the leaf back to its remaining sibling.
      await waitFor(() => expect(utils.queryByText(contentText(a))).toBeNull());
      await waitFor(() => expect(utils.getByText(contentText(b))).toBeTruthy());
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, a.key)).toBeUndefined();
        expect(panel.findTab(fetched.root, b.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should insert and select a fresh contentless tab from the add button", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const onSelect = vi.fn();
      const onCreateTab = (): panel.NewTab => ({
        variant: "view",
        type: "selector",
      });
      const utils = await renderMosaic({ panelKey: p.key, onSelect, onCreateTab });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      await act(async () => {
        fireEvent.click(utils.container.querySelector(".lyra-icon--add")!);
      });

      await waitFor(() => expect(onSelect).toHaveBeenCalledTimes(1));
      const newKey = onSelect.mock.calls[0][0] as string;
      // The harness doesn't route onSelect into a selected prop, so the new
      // tab renders into a detached portal; assert through the probe.
      await waitFor(() => expect(records.get(newKey)).toBeDefined());
      expect(records.get(newKey)?.type).toEqual("selector");
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, newKey)).toBeDefined();
      }, ROUND_TRIP);
    });

    // The document keeps one tab per resource, so a dropped resource that is already
    // open lands as the existing tab, and that tab is the one to select.
    it("should select the existing tab when a dropped resource is already open", async () => {
      const id = resourceID();
      const open: panel.Tab = { variant: "resource", key: uuid.create(), resource: id };
      const p = await createPanel(open, resourceTab());
      const onSelect = vi.fn();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw)];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic
                    onSelect={onSelect}
                    resolveDroppedTab={resolveDroppedTab}
                  >
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      // The add button shows once edit access resolves, which the drop needs.
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );

      const leaf = utils.container.querySelector(".pluto-mosaic__leaf")!;
      const b = leaf.getBoundingClientRect();
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.drop(leaf, {
          clientX: b.left + b.width / 2,
          clientY: b.top + b.height / 2,
          dataTransfer: new DataTransfer(),
        });
      });

      await waitFor(() => expect(onSelect).toHaveBeenCalledExactlyOnceWith(open.key));
    });

    // Content renders through a portal, so a yielding drag over it never reaches the
    // leaf. The content itself opens the tab beside its own.
    it("should open a yielding tab dropped on the content of a tab", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      const content = utils.container.querySelector(
        ".pluto-panel-mosaic__content-drop",
      );
      if (content == null) throw new Error("no tab content");
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.drop(content, { dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should split the pane when a yielding tab drops near an edge of a tab's content", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = async (
        key: string,
      ): Promise<panel.NewTab | undefined> =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      if (shown.variant !== "resource") throw new Error("not a resource tab");
      const content = await utils.findByText(
        `${shown.resource.type}:${shown.resource.key}`,
      );
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
      });
      // The content's own drop target marks itself droppable while the drag is over.
      const target = await waitFor(() => {
        const el = content.closest("[data-droppable]");
        expect(el).not.toBeNull();
        return el!;
      });
      const b = target.getBoundingClientRect();
      const edge = { clientX: b.right - 2, clientY: b.top + b.height / 2 };
      await act(async () => {
        fireEvent.dragEnter(content);
        fireEvent.dragOver(content, { ...edge, screenX: 1, screenY: 1 });
      });
      expect(document.querySelector('[data-drop-location="right"]')).not.toBeNull();
      await act(async () => {
        fireEvent.drop(content, { ...edge, dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(fetched.root.variant).toEqual("split");
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
        expect(panel.findTab(fetched.root, shown.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should hide the mask while a target in the content takes the drag", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const raw = JSON.stringify(resourceID());
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      // Takes every drag without marking itself, as a schematic canvas does.
      const InnerTarget = (): ReactElement => {
        const dropProps = Haul.useDrop({
          type: "inner",
          canDrop: () => true,
          onDrop: ({ items }) => items,
        });
        return <div {...dropProps}>inner target</div>;
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic>
                    {() => (
                      <div>
                        <span>bare content</span>
                        <InnerTarget />
                      </div>
                    )}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() =>
        expect(utils.container.querySelector(".lyra-icon--add")).not.toBeNull(),
      );
      const bare = await utils.findByText("bare content");
      const inner = utils.getByText("inner target");
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
        fireEvent.dragEnter(bare);
        fireEvent.dragOver(bare, { screenX: 1, screenY: 1 });
      });
      expect(document.querySelector("[data-drop-location]")).not.toBeNull();
      await act(async () => {
        fireEvent.dragEnter(inner);
        fireEvent.dragOver(inner, { screenX: 2, screenY: 2 });
      });
      expect(document.querySelector("[data-drop-location]")).toBeNull();
    });

    it("should open a tab dropped on the new tab button of a leaf", async () => {
      const shown = resourceTab();
      const p = await createPanel(shown);
      const id = resourceID();
      const raw = JSON.stringify(id);
      const resolveDroppedTab = (key: string): panel.NewTab | undefined =>
        key === raw ? { variant: "resource", resource: id } : undefined;
      const DragSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source", key: "source" });
        const items = [Mosaic.createTabCreateHaulItem(raw, { yielding: true })];
        return (
          <div
            draggable
            onDragStart={(event) => startDrag({ event, items, preview: null })}
          >
            source
          </div>
        );
      };
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragSource />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic resolveDroppedTab={resolveDroppedTab}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      const button = await waitFor(() => {
        const el = utils.container.querySelector(".pluto-panel-mosaic__create");
        if (el == null) throw new Error("no new tab button");
        return el;
      });
      await act(async () => {
        fireEvent.dragStart(utils.getByText("source"), {
          dataTransfer: new DataTransfer(),
        });
      });
      expect(button.hasAttribute("data-droppable")).toBe(true);
      fireEvent.dragEnter(button);
      expect(button.hasAttribute("data-drag-over")).toBe(true);
      await act(async () => {
        fireEvent.drop(button, { dataTransfer: new DataTransfer() });
      });
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTabByResource(fetched.root, id)).toBeDefined();
      }, ROUND_TRIP);
    });
  });

  describe("context menu", () => {
    // ExtraMenuProbe renders the tab key the menu resolved from the surrounding tab
    // scope, so specs can assert that extras are scoped to the right-clicked tab.
    const ExtraMenuProbe = (): ReactElement => {
      const tabKey = Panel.useOptionalTabKey();
      return <span>{`extra:${tabKey ?? "none"}`}</span>;
    };

    const contextMenu: Panel.MosaicProps["contextMenu"] = ({ keys }) =>
      keys.length === 0 ? (
        <ExtraMenuProbe />
      ) : (
        <>
          <Panel.CloseTabMenuItem />
          <Panel.SplitTabMenuItems />
          <ExtraMenuProbe />
        </>
      );

    // Renders a panel of the tabs with the first selected, and right-clicks the last.
    const openMenu = async (...tabs: panel.Tab[]) => {
      const p = await createPanel(...tabs);
      const utils = await renderMosaic({
        panelKey: p.key,
        selected: [tabs[0].key],
        tabName: () => <TabKeyNameProbe />,
        contextMenu,
      });
      await waitFor(() => expect(utils.getByText(contentText(tabs[0]))).toBeTruthy());
      fireEvent.contextMenu(utils.getByText(`name:${tabs[tabs.length - 1].key}`));
      await waitFor(() => expect(utils.getByText("Close")).toBeTruthy());
      return { p, utils };
    };

    it("should scope the menu to the right-clicked tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { utils } = await openMenu(a, b);

      expect(utils.getByText(`extra:${b.key}`)).toBeTruthy();
    });

    it("should close the right-clicked tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { p, utils } = await openMenu(a, b);

      await clickInPage(utils.getByText("Close"));

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.findTab(fetched.root, b.key)).toBeUndefined();
        expect(panel.findTab(fetched.root, a.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should split the right-clicked tab into a new leaf", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const { p, utils } = await openMenu(a, b);

      await clickInPage(utils.getByText("Split horizontally"));

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(fetched.root.variant).toEqual("split");
      }, ROUND_TRIP);
    });

    it("should omit split items for a tab that cannot be split", async () => {
      const a = resourceTab();
      const { utils } = await openMenu(a);

      expect(utils.queryByText("Split horizontally")).toBeNull();
      expect(utils.queryByText("Split vertically")).toBeNull();
    });

    it("should render extras alone when the right-click misses every tab", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const utils = await renderMosaic({
        panelKey: p.key,
        contextMenu,
      });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());

      // Right-click the tab bar past its last tab.
      const tablist = utils.getByRole("tablist");
      const tabs = utils.getAllByRole("tab");
      const last = tabs[tabs.length - 1].getBoundingClientRect();
      const bar = tablist.getBoundingClientRect();
      await userEvent.click(tablist, {
        button: "right",
        position: { x: last.right - bar.left + 10, y: bar.height / 2 },
      });

      await waitFor(() => expect(utils.getByText("extra:none")).toBeTruthy());
      expect(utils.queryByText("Close")).toBeNull();
    });
  });

  describe("cross-client sync", () => {
    it("should render a split dispatched by another client", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryByText(contentText(b))).toBeNull();

      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [
        panel.moveTab({
          key: b.key,
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);

      // After the split each tab is its own leaf's selection, so both attach
      // to the document.
      await waitFor(() => {
        expect(utils.getByText(contentText(a))).toBeTruthy();
        expect(utils.getByText(contentText(b))).toBeTruthy();
      }, ROUND_TRIP);
    });

    it("should update a tab's content when another client sets its resource", async () => {
      const tab = selectorTab();
      const p = await createPanel(tab);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(tab))).toBeTruthy());

      const resource = { type: "lineplot", key: uuid.create() } as const;
      await client.lineplots.create({
        key: resource.key,
        name: `mosaic-${resource.key}`,
        project: defaultProject,
      });
      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [
        panel.setTabResource({ key: tab.key, resource }),
      ]);

      await waitFor(
        () => expect(utils.getByText(`${resource.type}:${resource.key}`)).toBeTruthy(),
        ROUND_TRIP,
      );
    });

    it("should drop a tab removed by another client", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderMosaic({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.getAllByLabelText("Close")).toHaveLength(2);

      await writer.panels.retrieve(p.key);
      await writer.panels.dispatch(p.key, [panel.removeTab({ key: b.key })]);

      await waitFor(
        () => expect(utils.getAllByLabelText("Close")).toHaveLength(1),
        ROUND_TRIP,
      );
      expect(utils.getByText(contentText(a))).toBeTruthy();
    });
  });

  describe("cross-panel drag", () => {
    // A browser builds a drag event with no DataTransfer unless one is given.
    const dragStart = (el: Element): boolean =>
      fireEvent.dragStart(el, { dataTransfer: new DataTransfer() });
    // A drop at the leaf's center lands in the leaf, where an edge would split it.
    const drop = (el: Element): boolean => {
      const b = el.getBoundingClientRect();
      return fireEvent.drop(el, {
        clientX: b.left + b.width / 2,
        clientY: b.top + b.height / 2,
        dataTransfer: new DataTransfer(),
      });
    };

    // Two mosaics under one Haul.Provider stand in for two windows: Drift mirrors
    // the dragging state across real windows, so both see the same haul.
    const renderPair = async (
      a: panel.Panel,
      b: panel.Panel,
      onSelectB: (tabKey: string) => void,
    ): Promise<RenderResult> => {
      const tabName = () => <TabKeyNameProbe />;
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={a.key}>
                  <Panel.Mosaic tabName={tabName}>{children}</Panel.Mosaic>
                </Panel.Suspended>
                <Panel.Suspended panelKey={b.key}>
                  <Panel.Mosaic tabName={tabName} onSelect={onSelectB}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      return utils;
    };

    it("should carry the source panel and the full tab on a drag", async () => {
      const tab = resourceTab();
      const a = await createPanel(tab);
      const hauled: Haul.Item[] = [];
      const DragProbe = (): null => {
        const { items } = Haul.useDraggingState();
        hauled.splice(0, hauled.length, ...items);
        return null;
      };
      const tabName = () => <TabKeyNameProbe />;
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <DragProbe />
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={a.key}>
                  <Panel.Mosaic tabName={tabName}>{children}</Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() => expect(utils.getByText(`name:${tab.key}`)).toBeTruthy());

      await act(async () => {
        dragStart(utils.getByText(`name:${tab.key}`));
      });

      expect(hauled).toHaveLength(1);
      expect(hauled[0].key).toEqual(tab.key);
      expect(Panel.parseTabDragPayload(hauled[0].data)).toEqual({
        panel: a.key,
        tab,
      });
    });

    it("should move a tab dropped from another panel", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const target = resourceTab();
      const a = await createPanel(moved, stays);
      const b = await createPanel(target);
      const onSelectB = vi.fn();
      const utils = await renderPair(a, b, onSelectB);
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      expect(leaves).toHaveLength(2);
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
        drop(leaves[1]);
      });

      // The tab is selected once it has actually landed, so the source only gives it
      // up after the insert resolves.
      await waitFor(
        () => expect(onSelectB).toHaveBeenCalledWith(moved.key),
        ROUND_TRIP,
      );
      await waitFor(async () => {
        const [srcDoc, dstDoc] = await Promise.all([
          client.panels.retrieve(a.key),
          client.panels.retrieve(b.key),
        ]);
        expect(panel.findTab(srcDoc.root, moved.key)).toBeUndefined();
        expect(panel.findTab(srcDoc.root, stays.key)).toBeDefined();
        expect(panel.findTab(dstDoc.root, moved.key)).toEqual(moved);
        expect(panel.findTab(dstDoc.root, target.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    it("should keep a same-panel drop a plain move", async () => {
      const first = resourceTab();
      const second = resourceTab();
      const other = resourceTab();
      const a = await createPanel(first, second);
      const b = await createPanel(other);
      const utils = await renderPair(a, b, vi.fn());
      await waitFor(() => expect(utils.getByText(`name:${first.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      await act(async () => {
        dragStart(utils.getByText(`name:${first.key}`));
        drop(leaves[0]);
      });

      await waitFor(async () => {
        const fetched = await client.panels.retrieve(a.key);
        expect(panel.findTab(fetched.root, first.key)).toBeDefined();
        expect(panel.findTab(fetched.root, second.key)).toBeDefined();
      }, ROUND_TRIP);
    });

    // A drag fires no click, so a tab moved between leaves of one panel reaches its
    // new leaf unselected unless the drop selects it.
    it("should select a tab dropped into another leaf of the same panel", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const p = await splitPanel(moved, stays, resourceTab(), resourceTab());
      const onSelect = vi.fn();
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic tabName={() => <TabKeyNameProbe />} onSelect={onSelect}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      expect(leaves).toHaveLength(2);
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
        drop(leaves[1]);
      });

      expect(onSelect).toHaveBeenCalledWith(moved.key);
      await waitFor(async () => {
        const fetched = await client.panels.retrieve(p.key);
        expect(panel.leafTabGroups(fetched.root)).toEqual([
          [stays.key],
          expect.arrayContaining([moved.key]),
        ]);
      }, ROUND_TRIP);
    });

    // Another client can close the dragged tab before the drop lands. The move is
    // then a no-op, and naming the tab to a selection handler would name one this
    // panel no longer holds.
    it("should not select a dragged tab another client closed mid-drag", async () => {
      const moved = resourceTab();
      const stays = resourceTab();
      const p = await splitPanel(moved, stays, resourceTab(), resourceTab());
      const onSelect = vi.fn();
      let utils!: RenderResult;
      await act(async () => {
        utils = render(
          <Shortcut.Provider bindings={CREATE_TAB_BINDINGS}>
            <Haul.Provider>
              <Errors.SuspenseBoundary loading={<div>loading</div>}>
                <Panel.Suspended panelKey={p.key}>
                  <Panel.Mosaic tabName={() => <TabKeyNameProbe />} onSelect={onSelect}>
                    {children}
                  </Panel.Mosaic>
                </Panel.Suspended>
              </Errors.SuspenseBoundary>
            </Haul.Provider>
          </Shortcut.Provider>,
          { wrapper },
        );
      });
      await waitFor(() => expect(utils.getByText(`name:${moved.key}`)).toBeTruthy());

      const leaves = utils.container.querySelectorAll(".pluto-mosaic__leaf");
      await act(async () => {
        dragStart(utils.getByText(`name:${moved.key}`));
      });
      await writer.panels.retrieve(p.key);
      await act(async () => {
        await writer.panels.dispatch(p.key, [panel.removeTab({ key: moved.key })]);
      });
      await waitFor(
        () => expect(utils.queryByText(`name:${moved.key}`)).toBeNull(),
        ROUND_TRIP,
      );

      await act(async () => {
        drop(leaves[1]);
      });
      expect(onSelect).not.toHaveBeenCalled();
    });
  });

  describe("without update permission", () => {
    let readOnly: FC<PropsWithChildren>;

    beforeEach(async () => {
      const viewer = await createTestClientWithPolicy(client, {
        name: uuid.create(),
        objects: [
          panel.TYPE_RESOURCE_ID,
          project.TYPE_RESOURCE_ID,
          user.TYPE_RESOURCE_ID,
          access.role.TYPE_RESOURCE_ID,
          access.policy.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      });
      readOnly = await createAsyncSynnaxWrapper({ client: viewer });
    });

    const renderReadOnly = async (
      props: Omit<Panel.MosaicProps, "children"> & { panelKey: panel.Key },
    ): Promise<RenderResult> => {
      wrapper = readOnly;
      return await renderMosaic(props);
    };

    it("should offer no close button on any tab", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() => expect(utils.getByText(contentText(a))).toBeTruthy());
      expect(utils.queryAllByLabelText("Close")).toHaveLength(0);
    });

    it("should offer no add button on any leaf", async () => {
      const p = await createPanel(resourceTab());
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() => expect(utils.container.textContent).toContain("lineplot:"));
      expect(utils.queryByLabelText("lyra-icon--add")).toBeNull();
    });

    it("should leave every tab undraggable", async () => {
      const a = resourceTab();
      const p = await createPanel(a);
      const utils = await renderReadOnly({
        panelKey: p.key,
        tabName: () => <TabKeyNameProbe />,
      });
      await waitFor(() => expect(utils.getByText(`name:${a.key}`)).toBeTruthy());
      const tab = utils.getByText(`name:${a.key}`).closest(Tabs.KEY_SELECTOR);
      assert(tab != null);
      expect(tab.getAttribute("draggable")).not.toBe("true");
    });

    it("should offer no resize handle between split panes", async () => {
      const a = resourceTab();
      const b = resourceTab();
      const p = await createPanel(a, b);
      await client.panels.dispatch(p.key, [
        panel.splitTab({ key: b.key, direction: "x" }),
      ]);
      const utils = await renderReadOnly({ panelKey: p.key });
      await waitFor(() =>
        expect(utils.container.querySelectorAll(".pluto-mosaic__leaf")).toHaveLength(2),
      );
      expect(utils.container.querySelectorAll(".lyra-resize__handle")).toHaveLength(0);
    });

    it("should offer neither close nor split in the tab context menu", async () => {
      const a = resourceTab();
      const p = await createPanel(a, resourceTab());
      const utils = await renderReadOnly({
        panelKey: p.key,
        tabName: () => <TabKeyNameProbe />,
        contextMenu: () => (
          <>
            <Panel.CloseTabMenuItem />
            <Panel.SplitTabMenuItems />
          </>
        ),
      });
      await waitFor(() => expect(utils.getByText(`name:${a.key}`)).toBeTruthy());
      fireEvent.contextMenu(utils.getByText(`name:${a.key}`));
      await waitFor(() =>
        expect(document.querySelector(".lyra-menu-context")).toBeTruthy(),
      );
      expect(document.body.textContent).not.toContain("Close");
      expect(document.body.textContent).not.toContain("Split horizontally");
    });
  });
});
