// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, project, type Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import {
  findTreeRow,
  itemName,
  openTreeRowContextMenu,
  renderToolbar,
  searchTree,
} from "@/platform/tree/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  createTestClientWithGrants,
  getIconButton,
  getIconButtons,
  queryIcon,
  renderHookWithConsole,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
  uniqueToken,
  withSelectedProject,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

// The window mounts the toolbar with a project open.
const renderChannelToolbar = async (
  viewer: Synnax = client,
): Promise<{ store: TestStore; open: project.Key }> => {
  const { key: open } = await client.projects.create({ name: uniqueName("open") });
  const { store } = await renderToolbar(Channel.TOOLBAR.content, {
    client: viewer,
    items: Channel.TREE_ITEMS,
    preloadedState: withSelectedProject(open),
  });
  await screen.findByText("Channels");
  return { store, open };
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
    const { store } = await renderChannelToolbar();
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
  const createFolder = async (holder?: project.Key): Promise<string> => {
    const { name } = await client.groups.create({
      // The tree lists by name, so the folder stays ahead of those of other specs.
      name: `00_${uniqueName("folder")}`,
      scope: "channel",
      ...(holder != null && { parent: project.resourceID(holder) }),
    });
    return name;
  };

  it("should list the folders of the open project and the global folders", async () => {
    const { open } = await renderChannelToolbar();
    const { key: other } = await client.projects.create({ name: uniqueName("other") });
    const foreign = await createFolder(other);
    const own = await createFolder(open);
    const global = await createFolder();
    expect(await findTreeRow(itemName(own))).toBeTruthy();
    expect(await findTreeRow(itemName(global))).toBeTruthy();
    expect(screen.queryByText(itemName(foreign))).toBeNull();
  });

  it("should list the folders of the project that the user opens next", async () => {
    const { store, open } = await renderChannelToolbar();
    const first = await createFolder(open);
    expect(await findTreeRow(itemName(first))).toBeTruthy();
    const second = await createFolder(await selectTestProject(store, client));
    expect(await findTreeRow(itemName(second))).toBeTruthy();
    expect(screen.queryByText(itemName(first))).toBeNull();
  });
});

describe("channel/Toolbar permissions", () => {
  it("should withhold the create actions from a viewer", async () => {
    await renderChannelToolbar(await roles.get("Viewer"));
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
});
