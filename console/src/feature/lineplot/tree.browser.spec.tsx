// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  lineplot as clientLineplot,
  type lineplot,
  NotFoundError,
  type panel,
  project as clientProject,
  resource,
} from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Text } from "@synnaxlabs/lyra/text";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { LinePlot } from "@/feature/lineplot";
import { client, createPreloadedState, project } from "@/feature/lineplot/testutil";
import { Project } from "@/feature/project";
import {
  createBaseProps,
  createResource,
  createSelection,
  createState,
  findTreeRow,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const roles = new RoleClients(client);
import { Modals } from "@/platform/modals";
import { findButton, findLastButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import { documentIn } from "@/session/window/testutil";
import {
  awaitTextEditing,
  captureBrowserDownloads,
  commitTextEdit,
  createConsoleWrapper,
  createTestStore,
  resolveFocusedTab,
  type TestStore,
} from "@/testutil";

const CORE = createCore("test");

const Item = LinePlot.TREE_ITEMS.lineplot;

const createLinePlot = async (): Promise<lineplot.LinePlot> =>
  await client.linePlots.create({ project: await project(), name: uniqueName("plot") });

interface SetupParams {
  plots: lineplot.LinePlot[];
  overrides?: Partial<Tree.BaseProps>;
  withCore?: boolean;
}

const renderMenu = async ({ plots, overrides, withCore = false }: SetupParams) => {
  const store = await createTestStore({
    preloadedState: {
      ...createPreloadedState(plots[0].key),
      ...(withCore ? createCoreState([CORE], CORE.key) : {}),
    },
  });
  const Menu = Item.ContextMenu;
  if (Menu == null) throw new Error("TreeContextMenu not defined");
  const buildUI = (current: lineplot.LinePlot[]) => {
    const ids = current.map((p) => clientLineplot.resourceID(p.key));
    const props: Tree.ContextMenuProps = {
      ...createBaseProps({ client, store, overrides }),
      selection: createSelection({ ids }),
      state: createState(current.map((p, i) => createResource(ids[i], p.name))),
    };
    const itemID = List.itemNameID(resource.idToString(ids[0]));
    const element = (
      <Tree.Provider items={LinePlot.TREE_ITEMS}>
        <Menu {...props} />
        <Text.MaybeEditable id={itemID} value={current[0].name} onChange={() => {}} />
        <Modals.Stack />
      </Tree.Provider>
    );
    return { props, itemID, element };
  };
  const { props, itemID, element } = buildUI(plots);
  const { wrapper } = await createConsoleWrapper({ client, store });
  const utils = render(element, { wrapper });
  const rerenderWith = (current: lineplot.LinePlot[]): void => {
    utils.rerender(buildUI(current).element);
  };
  return { store, props, itemID, rerenderWith };
};

describe("lineplot/tree", () => {
  describe("TreeContextMenu", () => {
    it("copies the plot's properties to the clipboard", async () => {
      const writeText = stubClipboardWriteText();
      const plot = await createLinePlot();
      await renderMenu({ plots: [plot] });
      fireEvent.click(await screen.findByText("Copy as JSON"));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    });

    it("hides single-selection items for multi-selections", async () => {
      const [a, b] = [await createLinePlot(), await createLinePlot()];
      await renderMenu({ plots: [a, b] });
      expect(await screen.findByText("Delete")).toBeDefined();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Export")).toBeNull();
      expect(screen.queryByText("Copy link")).toBeNull();
    });

    it("deletes the plot and its session state after confirmation", async () => {
      const plot = await createLinePlot();
      const { store } = await renderMenu({ plots: [plot] });
      fireEvent.click(await screen.findByText("Delete"));
      await waitFor(() =>
        expect(
          screen.getByText(`Are you sure you want to delete ${plot.name}?`),
        ).toBeTruthy(),
      );
      fireEvent.click(findLastButton("Delete"));
      await waitFor(async () => {
        await expect(client.linePlots.retrieve(plot.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
      expect(
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], plot.key),
      ).toBeUndefined();
    });

    it("renames the plot on the Core", async () => {
      const plot = await createLinePlot();
      const { itemID } = await renderMenu({ plots: [plot] });
      fireEvent.click(await screen.findByText("Rename"));
      const el = await awaitTextEditing(itemID);
      const newName = uniqueName("renamed");
      await act(async () => {
        commitTextEdit(el, newName);
      });
      await waitFor(async () => {
        const renamed = await client.linePlots.retrieve(plot.key);
        expect(renamed.name).toBe(newName);
      });
    });

    it("exports the plot as a JSON download", async () => {
      const downloads = captureBrowserDownloads();
      const plot = await createLinePlot();
      await renderMenu({ plots: [plot] });
      fireEvent.click(await screen.findByText("Export"));
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toBe(`${plot.name}.json`);
    });

    it("copies a deep link to the clipboard", async () => {
      const writeText = stubClipboardWriteText();
      const plot = await createLinePlot();
      await renderMenu({ plots: [plot], withCore: true });
      fireEvent.click(await screen.findByText("Copy link"));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
      expect(writeText.mock.calls[0][0]).toEqual(
        expect.stringContaining(`?type=lineplot&key=${plot.key}`),
      );
    });

    it("leaves the plot in place when deletion is canceled", async () => {
      const plot = await createLinePlot();
      const control = await createLinePlot();
      const { rerenderWith } = await renderMenu({ plots: [plot] });
      fireEvent.click(await screen.findByText("Delete"));
      await waitFor(() =>
        expect(
          screen.getByText(`Are you sure you want to delete ${plot.name}?`),
        ).toBeTruthy(),
      );
      fireEvent.click(findButton("Cancel"));
      await waitFor(() =>
        expect(
          screen.queryByText(`Are you sure you want to delete ${plot.name}?`),
        ).toBeNull(),
      );
      rerenderWith([control]);
      fireEvent.click(await screen.findByText("Delete"));
      await waitFor(() =>
        expect(
          screen.getByText(`Are you sure you want to delete ${control.name}?`),
        ).toBeTruthy(),
      );
      fireEvent.click(findLastButton("Delete"));
      await waitFor(async () => {
        await expect(client.linePlots.retrieve(control.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
      await expect(client.linePlots.retrieve(plot.key)).resolves.toBeDefined();
    });
  });

  describe("onSelect", () => {
    it("retrieves the plot and opens it as a tab when double-clicked", async () => {
      const plot = await createLinePlot();
      const { store } = await renderLiveTree({
        client,
        root: clientProject.resourceID(await project()),
        items: { ...Project.TREE_ITEMS, ...LinePlot.TREE_ITEMS },
      });
      fireEvent.doubleClick(await findTreeRow(plot.name));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.key).toBe(plot.key);
    });
  });

  describe("haulItems", () => {
    it("returns a mosaic tab haul item for the resource", () => {
      const id = clientLineplot.resourceID("11111111-1111-1111-1111-111111111111");
      const items = Item.haulItems(createResource(id, "My Plot"), client);
      expect(items).toHaveLength(1);
      expect(items[0].key).toContain("lineplot:11111111-1111-1111-1111-111111111111");
    });
  });
});

describe("hover card", () => {
  interface Setup {
    projectKey: string;
    plot: lineplot.LinePlot;
    id: resource.ID;
  }

  const createSetup = async (): Promise<Setup> => {
    const projectKey = (await client.projects.create({ name: uniqueName("project") }))
      .key;
    const plot = await client.linePlots.create({
      project: projectKey,
      name: uniqueName("plot"),
    });
    return { projectKey, plot, id: clientLineplot.resourceID(plot.key) };
  };

  const createHolding = async (
    { projectKey, id }: Setup,
    name: string = uniqueName("panel"),
  ): Promise<panel.Panel> =>
    await client.panels.create({
      name,
      project: projectKey,
      root: {
        variant: "leaf",
        tabs: [{ variant: "resource", key: uuid.create(), resource: id }],
      },
    });

  const renderTree = async ({ projectKey }: Setup) =>
    await renderLiveTree({
      client,
      root: clientProject.resourceID(projectKey),
      items: { ...Project.TREE_ITEMS, ...LinePlot.TREE_ITEMS },
    });

  const marked = (store: TestStore): resource.ID | undefined =>
    Session.Panel.selectActiveWindow(store.getState())?.state.marked;

  const findCard = async (): Promise<HTMLElement> => await screen.findByRole("tooltip");

  it("should show the open icon while a panel holds the plot", async () => {
    const setup = await createSetup();
    await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    expect(within(row).queryByRole("img", { name: "Open" })).toBeNull();
    const p = await createHolding(setup);
    await within(row).findByRole("img", { name: "Open" });
    await act(async () => await client.panels.delete(p.key));
    await waitFor(() =>
      expect(within(row).queryByRole("img", { name: "Open" })).toBeNull(),
    );
  });

  it("should say in the card that a plot no panel holds is not open", async () => {
    const setup = await createSetup();
    await renderTree(setup);
    await userEvent.hover(await findTreeRow(setup.plot.name));
    const card = await findCard();
    expect(within(card).getByText(setup.plot.name)).toBeTruthy();
    expect(within(card).getByText("Not open")).toBeTruthy();
  });

  it("should put no button in the card, which the pointer cannot reach", async () => {
    const setup = await createSetup();
    await renderTree(setup);
    await userEvent.hover(await findTreeRow(setup.plot.name));
    const card = await findCard();
    await within(card).findByText("No channels");
    expect(within(card).queryByRole("button")).toBeNull();
  });

  it("should name the first holding panel in the strip and count the rest", async () => {
    const setup = await createSetup();
    const a = await createHolding(setup, uniqueName("a"));
    const b = await createHolding(setup, uniqueName("b"));
    const { store } = await renderTree(setup);
    const putFirst = (key: panel.Key): void =>
      act(() => void store.dispatch(Session.Panel.reorder({ key, index: 0 })));
    act(
      () =>
        void store.dispatch(
          Session.Panel.reconcileOrder({
            panels: [a, b].map(({ key, name }) => ({ key, name })),
          }),
        ),
    );
    putFirst(b.key);
    await userEvent.hover(await findTreeRow(setup.plot.name));
    const card = await findCard();
    // The count shares a line with the name.
    await waitFor(() => expect(card.textContent).toContain(`${b.name} +1`));
    expect(card.textContent).not.toContain(a.name);
    putFirst(a.key);
    await waitFor(() => expect(card.textContent).toContain(`${a.name} +1`));
    expect(card.textContent).not.toContain(b.name);
  });

  it("should show the facts of the plot and not its project", async () => {
    const setup = await createSetup();
    const proj = await client.projects.retrieve(setup.projectKey);
    await renderTree(setup);
    await userEvent.hover(await findTreeRow(setup.plot.name));
    const card = await findCard();
    await within(card).findByText("No channels");
    expect(within(card).queryByText(proj.name)).toBeNull();
  });

  it("should mark the plot while the pointer rests on it", async () => {
    const setup = await createSetup();
    await createHolding(setup);
    const { store } = await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    await within(row).findByRole("img", { name: "Open" });
    await userEvent.hover(row);
    await waitFor(() => expect(marked(store)).toEqual(setup.id));
    await userEvent.unhover(row);
    await waitFor(() => expect(marked(store)).toBeUndefined());
  });

  it("should not mark a plot no panel holds", async () => {
    const setup = await createSetup();
    const { store } = await renderTree(setup);
    await userEvent.hover(await findTreeRow(setup.plot.name));
    await findCard();
    expect(marked(store)).toBeUndefined();
  });

  it("should clear the mark and hide the card when a drag starts", async () => {
    const setup = await createSetup();
    await createHolding(setup);
    const { store } = await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    await within(row).findByRole("img", { name: "Open" });
    await userEvent.hover(row);
    await findCard();
    await waitFor(() => expect(marked(store)).toEqual(setup.id));
    const dataTransfer = new DataTransfer();
    act(() => void fireEvent.dragStart(row, { dataTransfer }));
    expect(marked(store)).toBeUndefined();
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
    act(() => void fireEvent.dragEnd(row, { dataTransfer }));
  });

  it("should clear the mark when the item leaves the tree", async () => {
    const setup = await createSetup();
    await createHolding(setup);
    const { store } = await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    await within(row).findByRole("img", { name: "Open" });
    await userEvent.hover(row);
    await waitFor(() => expect(marked(store)).toEqual(setup.id));
    await act(async () => await client.linePlots.delete(setup.plot.key));
    await waitFor(() => expect(marked(store)).toBeUndefined());
  });

  it("should open the card and mark the plot when the keys move to it", async () => {
    const setup = await createSetup();
    await createHolding(setup);
    const { store } = await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    await within(row).findByRole("img", { name: "Open" });
    act(() => screen.getByRole("tree").focus());
    await userEvent.keyboard("{ArrowDown}");
    const card = await findCard();
    expect(within(card).getByText(setup.plot.name)).toBeTruthy();
    await waitFor(() => expect(marked(store)).toEqual(setup.id));
  });

  it("should give the card and the mark back to the keyed plot after a hover", async () => {
    const setup = await createSetup();
    const other = await client.linePlots.create({
      project: setup.projectKey,
      name: uniqueName("plot"),
    });
    const otherID = clientLineplot.resourceID(other.key);
    await createHolding(setup);
    await createHolding({ ...setup, id: otherID });
    const { store } = await renderTree(setup);
    for (const name of [setup.plot.name, other.name])
      await within(await findTreeRow(name)).findByRole("img", { name: "Open" });
    act(() => screen.getByRole("tree").focus());
    await userEvent.keyboard("{ArrowDown}");
    const keyedCard = await findCard();
    const keyedIsFirst = within(keyedCard).queryByText(setup.plot.name) != null;
    const [keyedName, keyedID] = keyedIsFirst
      ? [setup.plot.name, setup.id]
      : [other.name, otherID];
    const [hoveredName, hoveredID] = keyedIsFirst
      ? [other.name, otherID]
      : [setup.plot.name, setup.id];
    await waitFor(() => expect(marked(store)).toEqual(keyedID));
    const hovered = await findTreeRow(hoveredName);
    await userEvent.hover(hovered);
    await waitFor(() => expect(marked(store)).toEqual(hoveredID));
    await waitFor(() =>
      expect(
        within(screen.getByRole("tooltip")).queryByText(hoveredName),
      ).not.toBeNull(),
    );
    await userEvent.unhover(hovered);
    await waitFor(() => expect(marked(store)).toEqual(keyedID));
    await waitFor(() => {
      const tips = screen.getAllByRole("tooltip");
      expect(tips.map((t) => within(t).queryByText(keyedName) != null)).toEqual([true]);
    });
  });

  it("should leave no card open after a click once the pointer leaves", async () => {
    const setup = await createSetup();
    await renderTree(setup);
    const row = await findTreeRow(setup.plot.name);
    await userEvent.click(row);
    await userEvent.unhover(row);
    await act(async () => {});
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
  });
});

describe("GROUP_MEMBER", () => {
  it("should list the line plots of a group", async () => {
    const projectKey = await project();
    const [grouped, loose] = [await createLinePlot(), await createLinePlot()];
    const group = await client.groups.create({
      name: uniqueName("group"),
      parent: clientProject.resourceID(projectKey),
    });
    await client.batch.send(client.linePlots.setGroupRequest(grouped.key, group.key));
    const names = (
      await LinePlot.GROUP_MEMBER.children(client, group.key).retrieveAll()
    ).map(({ name }) => name);
    expect(names).toContain(grouped.name);
    expect(names).not.toContain(loose.name);
  });
});

describe("permission to write the line plot", () => {
  it("should offer Reload Console", async () => {
    const plot = await createLinePlot();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [createResource(clientLineplot.resourceID(plot.key), plot.name)],
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should withhold rename, grouping, and delete from a viewer", async () => {
    const plot = await createLinePlot();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client: await roles.get("Viewer"),
      resources: [createResource(clientLineplot.resourceID(plot.key), plot.name)],
    });
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Move to new folder")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});
