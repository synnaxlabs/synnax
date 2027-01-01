// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel, Synnax, view } from "@synnaxlabs/client";
import { createPanelProject } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren, Suspense } from "react";
import { expect, onTestFinished } from "vitest";

import {
  createPanelWrapper,
  createServerPanel,
  type PanelWrapperParams,
  primePanel,
} from "@/platform/panel/testutil";
import { getBySelector, getIconButton, type TestStore } from "@/testutil";

export interface TabWrapperParams extends Pick<
  PanelWrapperParams,
  "skipPermissionLoad" | "bindings"
> {
  /** Creates the panel on the Core. */
  client: Synnax;
  /** The user the Console signs in as. Defaults to the client. */
  as?: Synnax;
  /** What the tab shows. A View.Frame reads its open view from it. */
  tab: panel.NewTab;
  /** Other tabs in the same leaf, after the tab. */
  beside?: panel.NewTab[];
  store?: TestStore;
}

export interface TabWrapper {
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
  panelKey: panel.Key;
  tabKey: panel.TabKey;
}

/**
 * Creates a panel on the Core with one tab, and a wrapper that renders its children in
 * that tab, with the panel already in the cache.
 */
export const createTabWrapper = async ({
  client,
  as = client,
  tab,
  beside = [],
  store,
  skipPermissionLoad,
  bindings,
}: TabWrapperParams): Promise<TabWrapper> => {
  const tabKey = uuid.create();
  const project = await createPanelProject(client);
  const { key: panelKey } = await createServerPanel(
    client,
    { variant: "leaf", tabs: [{ ...tab, key: tabKey }, ...beside] },
    project,
  );
  const { wrapper, store: resolved } = await createPanelWrapper({
    client: as,
    store,
    project,
    panelKey,
    tabKey,
    skipPermissionLoad,
    bindings,
  });
  await primePanel(wrapper, panelKey);
  // A tab suspends inside a boundary in the mosaic.
  const Tab: FC<PropsWithChildren> = ({ children }) =>
    createElement(wrapper, null, createElement(Suspense, null, children));
  return { wrapper: Tab, store: resolved, panelKey, tabKey };
};

/**
 * Creates a view on the Core, of ranges unless props give another. The view is deleted
 * once the test finishes, so call it only inside a test. The strip of views loads one
 * page, so views left behind would push new ones off it.
 */
export const createTestView = async (
  client: Synnax,
  props: view.New = { name: uniqueName("view"), type: "range" },
): Promise<view.View> => {
  const created = await client.views.create(props);
  onTestFinished(async () => await client.views.delete(created.key));
  return created;
};

/**
 * Creates a unique view name for a view that the spec creates through the Console, and
 * deletes the views with that name once the test finishes.
 */
export const createTestViewName = (client: Synnax, prefix = "view"): string => {
  const name = uniqueName(prefix);
  onTestFinished(async () => {
    const views = await client.views.retrieve({ where: { name: { eq: name } } });
    await client.views.delete(views.map((v) => v.key));
  });
  return name;
};

/**
 * Waits for the icon button with the given icon name in the mounted View.Toolbar, and
 * returns it.
 */
export const findToolbarIconButton = async (icon: string): Promise<HTMLButtonElement> =>
  await waitFor(() =>
    getIconButton(getBySelector(document.body, ".console-view__toolbar"), icon),
  );

/**
 * Opens the filter menu of the mounted editable view, then the submenu of the property
 * with the name, and returns the picker it opens.
 */
export const openFilterProperty = async (name: string): Promise<HTMLElement> => {
  fireEvent.click(await waitFor(() => getIconButton(document.body, "filter")));
  fireEvent.click(await screen.findByRole("menuitem", { name }));
  return await screen.findByRole("dialog", { name });
};

/** Opens the sort menu that shows the sort with the name, and returns its options. */
export const openSortMenu = async (name: string): Promise<(string | null)[]> => {
  fireEvent.click(await screen.findByRole("button", { name: new RegExp(name) }));
  // The rows of a view can be options too, so only the list of the menu counts.
  const option = await screen.findByRole("option", { name });
  const menu = option.closest<HTMLElement>("[role='listbox']");
  if (menu == null) throw new Error(`the ${name} option is not in a list`);
  return within(menu)
    .getAllByRole("option")
    .map((el) => el.textContent);
};

/** Expects a square button with its icon in the middle, as in a narrow toolbar. */
const expectIconButton = (button: HTMLElement): void => {
  const box = button.getBoundingClientRect();
  const icon = getBySelector(button, "svg").getBoundingClientRect();
  expect(box.width).toBeCloseTo(box.height, 0);
  expect(icon.x + icon.width / 2).toBeCloseTo(box.x + box.width / 2, 0);
  expect(icon.y + icon.height / 2).toBeCloseTo(box.y + box.height / 2, 0);
};

/** Waits for the filter and sort buttons, and expects each to be a centered icon. */
export const expectNarrowToolbar = async (): Promise<void> => {
  expectIconButton(await findToolbarIconButton("filter"));
  expectIconButton(getBySelector(document.body, ".console-view__sort-trigger"));
};

/**
 * Waits for the strip tab of the view with the name to be enabled, and returns it. The
 * tab is disabled until the grant to open a view loads.
 */
export const findViewTab = async (name: string): Promise<HTMLElement> => {
  const tab = await screen.findByRole("tab", { name });
  await waitFor(() => expect(tab.getAttribute("aria-disabled")).toBeNull());
  return tab;
};
