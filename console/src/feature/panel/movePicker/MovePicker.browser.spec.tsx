// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, type project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  renderHook,
  type RenderHookResult,
  screen,
  waitFor,
} from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { MovePicker } from "@/feature/panel/movePicker";
import { Modals } from "@/platform/modals";
import { createPanelWrapper } from "@/platform/panel/testutil";
import { Session } from "@/session";
import type { TestStore } from "@/testutil";

const client = createTestClient();

interface Harness {
  store: TestStore;
  source: panel.Panel;
  tab: panel.Tab;
  destination: panel.Panel;
  other: panel.Panel;
}

const createTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "t",
});

const rowNames = (): (string | null)[] =>
  Array.from(document.querySelectorAll(".console-panel-move-picker__row")).map(
    (row) => row.textContent,
  );

const createPanel = async (
  projectKey: project.Key,
  tabs: panel.Tab[],
  appearance: Pick<panel.New, "icon" | "color"> = {},
): Promise<panel.Panel> =>
  await client.panels.create({
    ...appearance,
    key: uuid.create(),
    name: uniqueName("panel"),
    project: projectKey,
    root: { variant: "leaf", tabs },
  });

const createHarness = async (): Promise<Harness> => {
  const { key: projectKey } = await client.projects.create({
    name: uniqueName("project"),
  });
  const tab = createTab();
  const source = await createPanel(projectKey, [tab]);
  const destination = await createPanel(projectKey, [createTab()], {
    icon: "valve",
    color: { type: "fixed", value: "#dc136c" },
  });
  const other = await createPanel(projectKey, [createTab()]);
  const { wrapper, store } = await createPanelWrapper({ client, project: projectKey });
  store.dispatch(Session.Panel.select({ key: source.key }));

  const Panels = wrapper;
  const pickerWrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Panels>
      {children}
      <Modals.Stack />
    </Panels>
  );
  let rendered!: RenderHookResult<ReturnType<typeof MovePicker.use>, unknown>;
  await act(async () => {
    rendered = renderHook(MovePicker.use, { wrapper: pickerWrapper });
  });
  await act(async () => {
    rendered.result.current({ origin: { panel: source.key, tab } });
  });
  await screen.findByText("Move to panel");
  return { store, source, tab, destination, other };
};

describe("MovePicker.use", () => {
  it("should move the tab into the panel the user picks", async () => {
    const { store, source, tab, destination } = await createHarness();
    const target = await screen.findByText(destination.name);
    await act(async () => {
      fireEvent.click(target);
    });
    await waitFor(async () => {
      const [srcDoc, dstDoc] = await Promise.all([
        client.panels.retrieve(source.key),
        client.panels.retrieve(destination.key),
      ]);
      expect(panel.findTab(dstDoc.root, tab.key)).toEqual(tab);
      expect(panel.findTab(srcDoc.root, tab.key)).toBeUndefined();
    });
    await waitFor(() =>
      expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
    );
  });

  it("should mint a panel holding the tab when Create panel is picked", async () => {
    const { store, source, tab } = await createHarness();
    const item = await screen.findByText("Create panel");
    await act(async () => {
      fireEvent.click(item);
    });
    await waitFor(() => {
      const selected = Session.Panel.selectSelected(store.getState());
      if (selected == null || selected === source.key)
        throw new Error("no minted panel selected");
    });
    const minted = Session.Panel.selectSelected(store.getState()) as panel.Key;
    await waitFor(async () => {
      const [srcDoc, mintedDoc] = await Promise.all([
        client.panels.retrieve(source.key),
        client.panels.retrieve(minted),
      ]);
      expect(panel.findTab(mintedDoc.root, tab.key)).toEqual(tab);
      expect(panel.findTab(srcDoc.root, tab.key)).toBeUndefined();
    });
  });

  // The picker offers the same panels the strip shows, so it has to list them in the
  // order the user set there.
  it("should list the panels in the strip's order", async () => {
    const { store, source, destination, other } = await createHarness();
    await screen.findByText(destination.name);
    await screen.findByText(other.name);
    const order = [source, destination, other].map(({ key, name }) => ({ key, name }));
    act(() => {
      store.dispatch(Session.Panel.reconcileOrder({ panels: order }));
      store.dispatch(Session.Panel.reorder({ key: destination.key, index: 0 }));
    });
    expect(rowNames()).toEqual([destination.name, other.name, "Create panel"]);
    act(() => {
      store.dispatch(Session.Panel.reorder({ key: other.key, index: 0 }));
    });
    expect(rowNames()).toEqual([other.name, destination.name, "Create panel"]);
  });

  it("should pin Create panel under a divider below the panels", async () => {
    const { destination } = await createHarness();
    await screen.findByText(destination.name);
    const list = screen.getByRole("listbox");
    const item = screen
      .getByText("Create panel")
      .closest<HTMLElement>('[role="option"]');
    expect(list.contains(item)).toBe(false);
    expect(item?.previousElementSibling?.classList).toContain("lyra-divider");
    expect(item?.previousElementSibling?.previousElementSibling).toBe(list);
  });

  it("should line Create panel up with the panels above it", async () => {
    const { destination } = await createHarness();
    const boxOf = (text: string): DOMRect => {
      const option = screen.getByText(text).closest('[role="option"]');
      if (option == null) throw new Error(`no option ${text}`);
      return option.getBoundingClientRect();
    };
    await screen.findByText(destination.name);
    const above = boxOf(destination.name);
    const pinned = boxOf("Create panel");
    expect(pinned.left).toBeCloseTo(above.left, 0);
    expect(pinned.right).toBeCloseTo(above.right, 0);
    expect(pinned.top - above.bottom).toBeLessThan(above.height);
  });

  it("should draw each panel's icon in its color", async () => {
    const { destination } = await createHarness();
    const row = (await screen.findByText(destination.name)).closest(
      ".console-panel-move-picker__row",
    );
    const icon = row?.querySelector<SVGElement>(".lyra-icon--valve");
    expect(icon?.style.getPropertyValue("--pluto-symbol-color")).toEqual(
      "220, 19, 108",
    );
  });

  // Moving a tab to the panel it already sits in is not a move, so the panel it came
  // from is not offered.
  it("should not offer the panel the tab came from", async () => {
    const { source, destination } = await createHarness();
    await screen.findByText(destination.name);
    expect(screen.queryByText(source.name)).toBeNull();
  });
});
