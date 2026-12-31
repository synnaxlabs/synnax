// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, group, project } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, Fragment } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Channel } from "@/feature/channel";
import {
  createVirtualChannel,
  findPlotLayout,
  PLOT_LAYOUT,
} from "@/feature/channel/testutil";
import { Group } from "@/feature/group";
import { Group as PlatformGroup } from "@/platform/group";
import { findLastEnabledButton } from "@/platform/modals/testutil";
import { createActiveState } from "@/platform/project/testutil";
import {
  findTreeRow,
  itemName,
  openTreeRootContextMenu,
  openTreeRowContextMenu,
  renderToolbar,
  retrieveChildGroupKeys,
  searchTree,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  awaitTextEditingElement,
  centerOf,
  commitTextEdit,
  createTestClientWithGrants,
  dragOnto,
  expectNear,
  getBySelector,
  getCaret,
  getIconButton,
  getIconButtons,
  queryIcon,
  renderHookWithConsole,
  resolveFocusedTab,
  type TestStore,
  textLeftOf,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const ITEMS = {
  ...Channel.TREE_ITEMS,
  ...Group.createTreeItems([Channel.GROUP_MEMBER]),
};

const createProject = async (): Promise<project.Project> =>
  await client.projects.create({ name: uniqueName("stand") });

interface RenderOptions {
  open?: project.Project;
  /** The keys of the toolbars whose Global section is open. */
  globalOpen?: string[];
  subject?: typeof client;
  /** Renders the layout beside the toolbar, as a drop target. */
  layout?: boolean;
}

const renderChannelToolbar = async ({
  open,
  globalOpen = [],
  subject = client,
  layout = false,
}: RenderOptions = {}): Promise<TestStore> => {
  const selected = open ?? (await createProject());
  const content = createElement(
    Fragment,
    null,
    Channel.TOOLBAR.content,
    layout && PLOT_LAYOUT,
  );
  const { store } = await renderToolbar(content, {
    client: subject,
    items: ITEMS,
    contextMenus: PlatformGroup.TREE_CONTEXT_MENUS,
    preloadedState: {
      [Session.Project.SLICE_NAME]: { ...createActiveState(selected), globalOpen },
    },
  });
  await screen.findByText("Channels");
  return store;
};

const createGroupedChannel = async (
  name: string,
): Promise<{ ch: channel.Channel; groupName: string }> => {
  const groupName = uniqueName("grp");
  const grp = await client.groups.create({ scope: "channel", name: groupName });
  const ch = await client.channels.create({
    name,
    dataType: DataType.FLOAT32,
    group: grp.key,
  });
  return { ch, groupName };
};

describe("channel/Toolbar", () => {
  it("opens the create channel modal from the toolbar action", async () => {
    await renderChannelToolbar();
    const create = await waitFor(() => getIconButton(document.body, "add"));
    fireEvent.click(create);
    expect(await screen.findByPlaceholderText("Channel name")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Virtual" })).toBeTruthy();
  });

  it("opens the channel explorer from the toolbar action", async () => {
    const store = await renderChannelToolbar();
    fireEvent.click(
      await screen.findByRole("button", { name: "Open channel explorer" }),
    );
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "view") throw new Error("focused tab is not a view");
    expect(tab.type).toBe(Channel.Explorer.TAB_TYPE);
  });

  it("opens the create calculated channel modal from the toolbar action", async () => {
    await renderChannelToolbar();
    const button = await waitFor(() =>
      getIconButton(document.body, "calculated-channel-create"),
    );
    await act(async () => fireEvent.click(button));
    expect(await screen.findByPlaceholderText("Channel name")).toBeTruthy();
    expect(await screen.findByText("Derivative")).toBeTruthy();
  });
});

describe("channel/Toolbar folders", () => {
  it("should list the folders of the open project and the global folders", async () => {
    const [open, other] = [await createProject(), await createProject()];
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    const foreign = await createFolder(other);
    const own = await createFolder(open);
    const atGlobal = await createFolder();
    const global = await findGlobal();
    expect(global.contains(await findTreeRow(own.name))).toBe(false);
    await findTreeRow(atGlobal.name, global);
    expect(screen.queryByText(itemName(foreign.name))).toBeNull();
  });

  it("should list the folders of the project that the user opens next", async () => {
    const [open, next] = [await createProject(), await createProject()];
    const store = await renderChannelToolbar({ open });
    const first = await createFolder(open);
    await findTreeRow(first.name);
    const second = await createFolder(next);
    act(() => {
      store.dispatch(Session.Project.select(next.key));
    });
    await findTreeRow(second.name);
    expect(screen.queryByText(itemName(first.name))).toBeNull();
  });
});

describe("channel/Toolbar permissions", () => {
  it("should withhold the create actions from a viewer", async () => {
    await renderChannelToolbar({ subject: await roles.get("Viewer") });
    // The tree can hold calculated channels, so only the header is checked.
    const header = document.querySelector(".console-toolbar__header");
    assertDefined(header);
    expect(getIconButtons(header, "add")).toHaveLength(0);
    expect(queryIcon(header, "calculated-channel-create")).toBeNull();
  });

  it("should hide the toolbar itself from a subject who cannot read channels", async () => {
    const denied = await createTestClientWithGrants(client);
    assertDefined(Channel.TOOLBAR.useVisible);
    const { result } = await renderHookWithConsole(Channel.TOOLBAR.useVisible, {
      client: denied,
    });
    await waitFor(() => expect(result.current).toBe(false));
  });
});

describe("channel/Toolbar search", () => {
  it("should find a channel by name and show its group", async () => {
    const tok = uniqueToken();
    const name = `${tok}_flow`;
    const { groupName } = await createGroupedChannel(name);
    await renderChannelToolbar();
    searchTree(tok);
    const row = await findTreeRow(itemName(name));
    expect(row.querySelector("mark")?.textContent).toBe(tok);
    expect(row.textContent).toContain(groupName);
  });

  it("should rename a channel from a search result", async () => {
    const tok = uniqueToken();
    const name = `${tok}_flow`;
    const { ch } = await createGroupedChannel(name);
    await renderChannelToolbar();
    searchTree(tok);
    await openTreeRowContextMenu(itemName(name));
    fireEvent.click(await screen.findByText("Rename"));
    const editor = await awaitTextEditingElement();
    expect(editor.textContent).toBe(name);
    expect(editor.querySelector("mark")).toBeNull();
    const renamed = `${tok}_renamed`;
    commitTextEdit(editor, renamed);
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).name).toBe(renamed),
    );
    expect(await findTreeRow(itemName(renamed))).toBeTruthy();
  });

  it("should find channels in the open project and in Global only", async () => {
    const tok = uniqueToken();
    const [open, other] = [await createProject(), await createProject()];
    const at = async (name: string, proj?: project.Project) => {
      const folder = await createFolder(proj);
      await client.channels.create({
        name: `${tok}_${name}`,
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      return folder.name;
    };
    const opened = await at("opened", open);
    await at("other", other);
    const global = await at("global");
    await renderChannelToolbar({ open, globalOpen: ["channel"] });
    await findGlobal();
    searchTree(tok);
    expect((await findTreeRow(itemName(`${tok}_opened`))).textContent).toContain(
      opened,
    );
    expect((await findTreeRow(itemName(`${tok}_global`))).textContent).toContain(
      global,
    );
    expect(screen.queryByText(itemName(`${tok}_other`))).toBeNull();
    expect(screen.queryByRole("region", { name: "Global" })).toBeNull();
  });
});

/** Creates a channel folder at the top of proj, or of Global when it is absent. */
const createFolder = async (proj?: project.Project): Promise<group.Group> =>
  await client.groups.create({
    name: uniqueName("folder"),
    scope: "channel",
    ...(proj != null && { parent: project.resourceID(proj.key) }),
  });

const createChannelIn = async (folder: group.Group): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });

const findGlobal = async (): Promise<HTMLElement> =>
  await screen.findByRole("region", { name: "Global" });

const projectOf = async (ch: channel.Channel): Promise<project.Key | undefined> =>
  (await createTestClient().channels.retrieve(ch.key)).project;

const parentKeyOf = async (g: group.Group): Promise<string | undefined> =>
  (await createTestClient().groups.retrieve({ key: g.key })).parent?.key;

const GLOBAL_OPEN = { globalOpen: ["channel"] };

describe("channel/Toolbar parts", () => {
  it("should show the open project and Global, and no other project", async () => {
    const [open, other] = [await createProject(), await createProject()];
    const inOpen = await createVirtualChannel(client, open.key);
    const folder = await createFolder(open);
    const inOther = await createVirtualChannel(client, other.key);
    const atGlobal = await createVirtualChannel(client);
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    const global = await findGlobal();
    expect(global.contains(await findTreeRow(inOpen.name))).toBe(false);
    expect(global.contains(await findTreeRow(folder.name))).toBe(false);
    await findTreeRow(atGlobal.name, global);
    expect(screen.queryByText(inOther.name)).toBeNull();
    expect(within(global).queryByText(inOpen.name)).toBeNull();
  });

  it("should start with Global closed, and open it again after a reload", async () => {
    const atGlobal = await createVirtualChannel(client);
    const store = await renderChannelToolbar();
    const global = await findGlobal();
    const header = within(global).getByRole("button", { name: "Global" });
    expect(header.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(header);
    await findTreeRow(atGlobal.name, global);
    const { globalOpen } = Session.Project.sliceStateZ.parse(
      JSON.parse(JSON.stringify(store.getState()[Session.Project.SLICE_NAME])),
    );
    expect(globalOpen).toEqual(["channel"]);
  });

  it("should line up the heading of Global with the folders under it", async () => {
    const folder = await createFolder();
    await renderChannelToolbar(GLOBAL_OPEN);
    const global = await findGlobal();
    const row = await findTreeRow(folder.name, global);
    const header = within(global).getByRole("button", { name: "Global" });
    expectNear(centerOf(getCaret(header)), centerOf(getCaret(row)));
    expectNear(
      centerOf(getBySelector(global, ".lyra-icon--core")),
      centerOf(getBySelector(row, ".lyra-icon--group")),
    );
    expectNear(textLeftOf(header), textLeftOf(within(row).getByText(folder.name)));
  });

  it("should show the channels of the project that opens next", async () => {
    const [open, next] = [await createProject(), await createProject()];
    const inOpen = await createVirtualChannel(client, open.key);
    const inNext = await createVirtualChannel(client, next.key);
    const store = await renderChannelToolbar({ open });
    await findTreeRow(inOpen.name);
    act(() => {
      store.dispatch(Session.Project.select(next.key));
    });
    await findTreeRow(inNext.name);
    expect(screen.queryByText(inOpen.name)).toBeNull();
  });
});

describe("channel/Toolbar moves between parts", () => {
  it("should move a global channel dropped on the project", async () => {
    const open = await createProject();
    const beside = await createVirtualChannel(client, open.key);
    const ch = await createVirtualChannel(client);
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    const global = await findGlobal();
    dragOnto(await findTreeRow(ch.name, global), await findTreeRow(beside.name));
    await waitFor(async () => expect(await projectOf(ch)).toBe(open.key));
    await waitFor(() => expect(within(global).queryByText(ch.name)).toBeNull());
    expect(global.contains(await findTreeRow(ch.name))).toBe(false);
  });

  it("should move a folder and its subfolder dropped on closed Global", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const inner = await client.groups.create({
      name: uniqueName("inner"),
      parent: group.resourceID(folder.key),
    });
    const ch = await createChannelIn(inner);
    await renderChannelToolbar({ open });
    dragOnto(await findTreeRow(folder.name), await findGlobal());
    await waitFor(async () => expect(await parentKeyOf(folder)).toBeUndefined());
    expect(await projectOf(ch)).toBeUndefined();
    expect(await parentKeyOf(inner)).toBe(folder.key);
  });

  it("should move a global channel into the project folder it drops on", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const ch = await createVirtualChannel(client);
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    const from = await findTreeRow(ch.name, await findGlobal());
    dragOnto(from, await findTreeRow(folder.name));
    await waitFor(async () =>
      expect((await createTestClient().channels.retrieve(ch.key)).group).toBe(
        folder.key,
      ),
    );
    expect(await projectOf(ch)).toBe(open.key);
  });

  it("should refuse a move that breaks a link, and move nothing", async () => {
    const open = await createProject();
    const source = await createVirtualChannel(client, open.key);
    const { output } = await client.calculations.create({
      name: uniqueName("calc"),
      expression: `return ${source.name} * 2`,
      project: open.key,
    });
    const calculated = await client.channels.retrieve(output);
    await renderChannelToolbar({ open });
    dragOnto(await findTreeRow(calculated.name), await findGlobal());
    await screen.findByText(`Move ${calculated.name} to Global`);
    fireEvent.click(await findLastEnabledButton("Move"));
    await screen.findByText("A global record can use only global records.");
    expect(await projectOf(calculated)).toBe(open.key);
  });

  it("should refuse a move into the project of a channel that another project uses", async () => {
    const open = await createProject();
    const other = await createProject();
    const beside = await createVirtualChannel(client, open.key);
    const source = await createVirtualChannel(client);
    await client.calculations.create({
      name: uniqueName("calc"),
      expression: `return ${source.name} * 2`,
      project: other.key,
    });
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    const from = await findTreeRow(source.name, await findGlobal());
    dragOnto(from, await findTreeRow(beside.name));
    fireEvent.click(await findLastEnabledButton("Move"));
    await screen.findByText("A project cannot use another project's records.");
    expect(await projectOf(source)).toBeUndefined();
  });

  it("should not take a channel out of its folder", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const ch = await createChannelIn(folder);
    await renderChannelToolbar({ open });
    const row = await findTreeRow(folder.name);
    fireEvent.click(row);
    const global = await findGlobal();
    const inner = await findTreeRow(ch.name);
    fireEvent.dragStart(inner, { dataTransfer: new DataTransfer() });
    await act(async () => {});
    expect(global.hasAttribute("data-droppable")).toBe(false);
    fireEvent.dragEnd(inner, { dataTransfer: new DataTransfer() });
    // The folder sits at the top, so the same drag of it is taken.
    fireEvent.dragStart(row, { dataTransfer: new DataTransfer() });
    await waitFor(() => expect(global.hasAttribute("data-droppable")).toBe(true));
  });

  it("should open Global after a drag rests on it for half a second", async () => {
    const open = await createProject();
    const ch = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open });
    const row = await findTreeRow(ch.name);
    const global = await findGlobal();
    const header = within(global).getByRole("button", { name: "Global" });
    const expanded = () => header.getAttribute("aria-expanded");
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(row, { dataTransfer });
    await waitFor(() => expect(global.hasAttribute("data-droppable")).toBe(true));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      fireEvent.dragOver(header, { dataTransfer, screenX: 1 });
      act(() => {
        vi.advanceTimersByTime(499);
      });
      fireEvent.dragLeave(global, { dataTransfer, relatedTarget: row });
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(expanded()).toBe("false");
      fireEvent.dragOver(header, { dataTransfer, screenX: 2 });
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(expanded()).toBe("true");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("channel/Toolbar drags into the layout", () => {
  it("should open a plot of a Global channel in the open project", async () => {
    const open = await createProject();
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
    });
    const store = await renderChannelToolbar({ open, ...GLOBAL_OPEN, layout: true });
    const layout = await findPlotLayout();
    const row = await findTreeRow(ch.name, await findGlobal());
    dragOnto(row, layout);
    const tab = await resolveFocusedTab(store, client);
    assert(tab.variant === "resource");
    const plot = await client.linePlots.retrieve(tab.resource.key);
    expect(plot.channels.y1).toEqual([ch.key]);
    expect(plot.project).toBe(open.key);
    expect(await projectOf(ch)).toBeUndefined();
  });
});

describe("channel/Toolbar menus", () => {
  it("should move a channel to Global and back from its menu", async () => {
    const open = await createProject();
    const ch = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open, ...GLOBAL_OPEN });
    await openTreeRowContextMenu(ch.name);
    fireEvent.click(await screen.findByText("Move to Global"));
    await waitFor(async () => expect(await projectOf(ch)).toBeUndefined());
    await openTreeRowContextMenu(ch.name, await findGlobal());
    fireEvent.click(await screen.findByText(`Move to ${open.name}`));
    await waitFor(async () => expect(await projectOf(ch)).toBe(open.key));
  });

  it("should move a folder to Global from its menu", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    await renderChannelToolbar({ open });
    await openTreeRowContextMenu(folder.name);
    fireEvent.click(await screen.findByText("Move to Global"));
    await waitFor(async () => expect(await parentKeyOf(folder)).toBeUndefined());
  });

  it("should move a channel and a folder together from their menu", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const ch = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(ch.name));
    fireEvent.click(await findTreeRow(folder.name), { ctrlKey: true, metaKey: true });
    await openTreeRowContextMenu(ch.name);
    fireEvent.click(await screen.findByText("Move to Global"));
    await waitFor(async () => expect(await projectOf(ch)).toBeUndefined());
    expect(await parentKeyOf(folder)).toBeUndefined();
  });

  it("should not offer the move for a channel in a folder", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const ch = await createChannelIn(folder);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(folder.name));
    await openTreeRowContextMenu(ch.name);
    // The same permission shows both items.
    await screen.findByText("Move to new folder");
    expect(screen.queryByText("Move to Global")).toBeNull();
  });

  it("should not offer the move when part of the selection is in a folder", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const other = await createFolder(open);
    const ch = await createChannelIn(other);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(other.name));
    fireEvent.click(await findTreeRow(ch.name));
    fireEvent.click(await findTreeRow(folder.name), { ctrlKey: true, metaKey: true });
    await openTreeRowContextMenu(folder.name);
    // The same permission shows both items.
    await screen.findByText("Move to new folder");
    expect(screen.queryByText("Move to Global")).toBeNull();
  });

  it("should move a folder selected with a channel in it as one item", async () => {
    const open = await createProject();
    const folder = await createFolder(open);
    const ch = await createChannelIn(folder);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(folder.name));
    fireEvent.click(await findTreeRow(ch.name), { ctrlKey: true, metaKey: true });
    await openTreeRowContextMenu(folder.name);
    fireEvent.click(await screen.findByText("Move to Global"));
    await waitFor(async () => expect(await parentKeyOf(folder)).toBeUndefined());
    expect((await client.channels.retrieve(ch.key)).group).toBe(folder.key);
  });

  it("should put a new folder at the top of the part it is made in", async () => {
    const open = await createProject();
    const ch = await createVirtualChannel(client, open.key);
    const other = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(ch.name));
    fireEvent.click(await findTreeRow(other.name), { ctrlKey: true, metaKey: true });
    await openTreeRowContextMenu(ch.name);
    fireEvent.click(await screen.findByText("Move to new folder"));
    commitTextEdit(await awaitTextEditingElement(), uniqueName("made"));
    const parent = project.resourceID(open.key);
    await waitFor(async () =>
      expect(await retrieveChildGroupKeys(client, parent)).toHaveLength(1),
    );
    await waitFor(async () => {
      const [key] = await retrieveChildGroupKeys(client, parent);
      const read = await createTestClient().channels.retrieve(ch.key);
      expect([read.group, read.project]).toEqual([key, open.key]);
    });
  });

  it("should keep a new folder of a nested folder and a channel in their project", async () => {
    const open = await createProject();
    const outer = await createFolder(open);
    const nested = await client.groups.create({
      parent: group.resourceID(outer.key),
      name: uniqueName("nested"),
    });
    const ch = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open });
    fireEvent.click(await findTreeRow(outer.name));
    fireEvent.click(await findTreeRow(nested.name));
    fireEvent.click(await findTreeRow(ch.name), { ctrlKey: true, metaKey: true });
    await openTreeRowContextMenu(ch.name);
    fireEvent.click(await screen.findByText("Move to new folder"));
    commitTextEdit(await awaitTextEditingElement(), uniqueName("made"));
    await waitFor(async () => {
      const read = createTestClient();
      const { group: made } = await read.channels.retrieve(ch.key);
      if (made == null) throw new Error(`${ch.name} is in no folder`);
      expect(await parentKeyOf(nested)).toBe(made);
      const { parent } = await read.groups.retrieve({ key: made });
      expect(parent).toEqual(project.resourceID(open.key));
    });
  });

  it("should put a folder from the menu of the empty space in the open project", async () => {
    const open = await createProject();
    const ch = await createVirtualChannel(client, open.key);
    await renderChannelToolbar({ open });
    await findTreeRow(ch.name);
    await openTreeRootContextMenu();
    fireEvent.click(await screen.findByText("Create folder"));
    const editable = await awaitTextEditingElement();
    const name = uniqueName("made");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    await waitFor(async () => {
      const made = await client.groups.retrieve({
        parents: [project.resourceID(open.key)],
      });
      expect(made.map((g) => [g.name, g.scope])).toEqual([[name, "channel"]]);
    });
  });
});
