// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, panel, task, view } from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  failRequests,
  holdChanges,
  holdResponses,
  newVirtualChannel,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { createReadTask } from "@/feature/channel/testutil";
import { Group } from "@/feature/group";
import { Task } from "@/feature/task";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { createResource, findTreeRow } from "@/platform/tree/testutil";
import { UsedBy } from "@/platform/used-by";
import { createTabWrapper } from "@/platform/view/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  createConsoleWrapper,
  renderLazy,
  resolveFocusedTab,
} from "@/testutil";

const { Content: Explorer } = Channel.Explorer.TAB;
const pane = () => within(screen.getByLabelText("Channel inspector"));
const toggle = () => fireEvent.click(screen.getByRole("button", { name: "Inspector" }));

const openExplorer = async (
  layout: view.ChannelLayout,
  { filtered = true, client = createTestClient() } = {},
) => {
  let statuses: Status.NotificationSpec[] = [];
  const folder = await createChannelGroup(client);
  const input = await newVirtualChannel(client, folder);
  const other = await newVirtualChannel(client, folder);
  const shown = await client.views.create({
    name: uniqueName("view"),
    type: "channel",
    layout,
    where: filtered ? { within: [folder.key] } : undefined,
  });
  onTestFinished(async () => await client.views.delete(shown.key));
  const { wrapper, store, panelKey, tabKey } = await createTabWrapper({
    client,
    tab: { variant: "resource", resource: view.resourceID(shown.key) },
  });
  const nextClient = createTestClient();
  const Tab = () => {
    const [viewer, setViewer] = useState(client);

    return (
      <Synnax.TestProvider client={viewer}>
        <button onClick={() => setViewer(nextClient)}>Switch client</button>
        <Tree.Provider
          items={{
            ...Channel.TREE_ITEMS,
            ...Task.TREE_ITEMS,
            ...Group.createTreeItems([Channel.GROUP_MEMBER]),
          }}
        >
          <div style={{ height: 600 }}>
            <Explorer />
          </div>
          <Modals.Stack />
          <CaptureStatuses onStatuses={(next) => (statuses = next)} />
        </Tree.Provider>
      </Synnax.TestProvider>
    );
  };
  await renderLazy(<Tab />, { wrapper });
  const select = async (name: string) => {
    const item = await screen.findByRole(layout === "list" ? "listitem" : "treeitem", {
      name: new RegExp(name),
    });
    fireEvent.click(item, { ctrlKey: layout === "list" });
  };
  await screen.findByPlaceholderText("Search channels...");
  toggle();
  return {
    client,
    input,
    other,
    select,
    store,
    panelKey,
    tabKey,
    folder,
    nextClient,
    notifications: () => statuses,
  };
};

describe("channel inspector", () => {
  it("should keep the direction and full ID on both routes for resolved rows", () => {
    const selected = vi.fn();
    const row = createResource({ type: "task", key: "23" }, "pump");
    const calc = createResource({ type: "calculation", key: "23" }, "feed");
    const opened = vi.fn();
    render(
      <Tree.Provider items={{ task: Tree.createItem({ useOnSelect: () => opened }) }}>
        <UsedBy.Rows
          rows={[
            { resource: row, direction: "write" },
            { resource: row, direction: "read" },
            { resource: calc, direction: "read" },
          ]}
          action={({ resource, direction }, open) =>
            () => {
              selected(resource.id, direction);
              open?.(resource);
            }}
        />
      </Tree.Provider>,
    );
    const group = (name: string) => within(screen.getByRole("group", { name }));
    fireEvent.click(group("Written by").getByText(row.name));
    fireEvent.click(group("Read by").getByText(row.name));
    fireEvent.click(group("Read by").getByText(calc.name));
    expect(selected.mock.calls).toEqual([
      [row.id, "write"],
      [row.id, "read"],
      [calc.id, "read"],
    ]);
    expect(opened.mock.calls).toEqual([[row], [row]]);
  });

  it("should skip the tree action when another caller overrides it", async () => {
    const client = createTestClient();
    const ch = await newVirtualChannel(client);
    const { wrapper } = await createConsoleWrapper({ client });
    const order = vi.fn();
    const item = Tree.createItem({
      useOnSelect: () => {
        throw new Error("The override must not mount the tree action");
      },
    });
    await renderLazy(
      <Tree.Provider items={{ channel: item }}>
        <UsedBy.List
          kind="channel"
          uses={[{ id: channel.resourceID(ch.key) }]}
          onSelect={() => order("select")}
          selects={{ channel: order }}
        />
      </Tree.Provider>,
      { wrapper },
    );
    fireEvent.click(await screen.findByText(ch.name));
    expect(order.mock.calls).toEqual([["select"], [String(ch.key)]]);
  });

  it.each(["tree", "list"] as const)(
    "should follow a rename of the selected channel in the %s",
    async (layout) => {
      const { input, select, nextClient } = await openExplorer(layout);
      await select(input.name);
      await pane().findByText("Nothing uses this channel.");
      const name = uniqueName("renamed");
      await nextClient.channels.rename(input.key, name);
      expect(await pane().findByText(name)).toBeVisible();
      expect(pane().queryByText(input.name)).toBeNull();
      expect(await pane().findByText("Nothing uses this channel.")).toBeVisible();
    },
  );

  it("should open the task writing the selected tree channel", async () => {
    const { client, input, select, store } = await openExplorer("tree");
    const writer = await createReadTask(client, [input.key]);
    await select(input.name);
    const writes = await pane().findByRole("group", { name: "Written by" });
    const inspector = screen.getByLabelText("Channel inspector");
    expect(inspector.scrollHeight).toBeLessThanOrEqual(inspector.clientHeight);
    fireEvent.click(within(writes).getByText(writer.name));
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.type === "task",
    );
    expect(tab).toMatchObject({
      variant: "resource",
      resource: task.resourceID(writer.key),
    });
  });

  it("should open the calculation editor for the current output", async () => {
    const { client, input, select, folder } = await openExplorer("list");
    const output = uniqueName("output");
    await client.calculations.create({
      name: output,
      expression: `return ${folder.name}.${input.name} * 2`,
    });
    await select(input.name);
    const reads = await pane().findByRole("group", { name: "Read by" });
    fireEvent.click(within(reads).getByText(output));
    expect(await screen.findByDisplayValue(output)).toBeVisible();
    expect(screen.getByRole("button", { name: "Save" })).toBeVisible();
  });

  it.each(["current", "lost focus"] as const)(
    "should report an unverified calculation output only for a current panel (%s)",
    async (state) => {
      const client = createTestClient();
      const changes = holdChanges(client);
      const { input, select, folder, nextClient, notifications, store } =
        await openExplorer("list", { client });
      const name = uniqueName("output");
      const calc = await client.calculations.create({
        name,
        expression: `return ${folder.name}.${input.name} * 2`,
      });
      await select(input.name);
      const row = await pane().findByText(name);
      // Delete after the calculation read and before the output check. Its change
      // arrives later, so the click still owns the row.
      changes.engage();
      const held = holdResponses(client, "/calculation/retrieve");
      fireEvent.click(row);
      await held.responded;
      await nextClient.calculations.delete(calc.key);
      if (state === "lost focus")
        pane()
          .getByRole("button", { name: "Refresh uses" })
          .addEventListener(
            "focus",
            () => store.dispatch(Session.Panel.clearSelected({})),
            { once: true },
          );
      held.release();
      const failures = () =>
        notifications().filter((s) => s.message === "Failed to open calculation");
      if (state === "current") {
        await waitFor(() => expect(failures()).toHaveLength(1));
        expect(failures()[0]).toMatchObject({
          name,
          count: 1,
          variant: "error",
          description:
            "Could not verify the output channel. Refresh the channel uses and try again.",
        });
        expect(await pane().findByText(name)).toBeVisible();
        changes.release();
        await pane().findByText("Nothing uses this channel.");
      } else {
        await waitFor(() =>
          expect(screen.queryByLabelText("Channel inspector")).toBeNull(),
        );
        expect(failures()).toHaveLength(0);
      }
      expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    },
  );

  it("should clear the prior uses while several channels are checked", async () => {
    const { input, other, select, client } = await openExplorer("list");
    const writer = await createReadTask(client, [input.key]);
    await select(input.name);
    expect(await pane().findByText(writer.name)).toBeVisible();
    await select(other.name);
    expect(await pane().findByText("2 channels selected")).toBeVisible();
    expect(pane().queryByText(writer.name)).toBeNull();
    await select(input.name);
    expect(await pane().findByText("Nothing uses this channel.")).toBeVisible();
  });

  it("should replace the uses on a remote link change", async () => {
    const { input, select } = await openExplorer("tree");
    await select(input.name);
    const unused = "Nothing uses this channel.";
    expect(await pane().findByText(unused)).toBeVisible();
    const other = createTestClient();
    const writer = await createReadTask(other, [input.key]);
    expect(await pane().findByText(writer.name)).toBeVisible();
    await other.tasks.delete(writer.key);
    expect(await pane().findByText(unused)).toBeVisible();
    expect(pane().queryByText(writer.name)).toBeNull();
  });

  it("should ignore a folder and the selection of the tree behind search", async () => {
    const { client, input, other, folder } = await openExplorer("tree", {
      filtered: false,
    });
    const writer = await createReadTask(client, [input.key]);
    fireEvent.click(await findTreeRow(folder.name));
    expect(pane().getByText("Select a channel to see what uses it.")).toBeVisible();
    fireEvent.click(await findTreeRow(input.name));
    expect(await pane().findByText(writer.name)).toBeVisible();
    fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
      target: { value: other.name },
    });
    await waitFor(() =>
      expect(
        screen.queryByRole("treeitem", { name: new RegExp(input.name) }),
      ).toBeNull(),
    );
    expect(
      await screen.findByText("Select a channel to see what uses it."),
    ).toBeVisible();
    fireEvent.click(
      await screen.findByRole("treeitem", { name: new RegExp(other.name) }),
    );
    expect(await pane().findByText("Nothing uses this channel.")).toBeVisible();
    expect(pane().queryByText(writer.name)).toBeNull();
    expect(screen.getAllByLabelText("Channel inspector")).toHaveLength(1);
  });

  it("should retry both reads after a failed refresh", async () => {
    const { client, input, select } = await openExplorer("list");
    const writer = await createReadTask(client, [input.key]);
    await select(input.name);
    await pane().findByText(writer.name);
    const fault = failRequests(
      client,
      "/resource/retrieve",
      new Error("lookup stopped"),
    );
    fireEvent.click(pane().getByRole("button", { name: "Refresh uses" }));
    const retry = await pane().findByRole("button", { name: "Retry" });
    expect(fault.failed()).toBe(1);
    expect(pane().queryByText(writer.name)).toBeNull();
    expect(await pane().findByText("lookup stopped")).toBeVisible();
    spyOnSend(client).mockRestore();
    const held = holdResponses(client, "/channel/retrieve");
    fireEvent.click(retry);
    expect(pane().queryByText("lookup stopped")).toBeNull();
    expect(pane().queryByText("Loading uses…")).toBeNull();
    await held.responded;
    expect(await pane().findByText("Loading uses…")).toBeVisible();
    held.release();
    expect(await pane().findByText(writer.name)).toBeVisible();
    expect(pane().queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("should recheck the active panel after the focus callback", async () => {
    const { client, input, select, store, panelKey, nextClient } =
      await openExplorer("tree");
    const writer = await createReadTask(client, [input.key]);
    await select(input.name);
    const entry = await pane().findByText(writer.name);
    const button = pane().getByRole("button", { name: "Refresh uses" });
    button.addEventListener(
      "focus",
      () => store.dispatch(Session.Panel.clearSelected({})),
      { once: true },
    );
    fireEvent.click(entry);
    await waitFor(() =>
      expect(screen.queryByLabelText("Channel inspector")).toBeNull(),
    );
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
    const doc = await nextClient.panels.retrieve(panelKey);
    expect(
      panel.findTabByResource(doc.root, task.resourceID(writer.key)),
    ).toBeUndefined();
  });

  it("should discard a calculation open when the layout changes", async () => {
    const { client, input, select, folder } = await openExplorer("list");
    const output = uniqueName("calc");
    await client.calculations.create({
      name: output,
      expression: `return ${folder.name}.${input.name} * 3`,
    });
    await select(input.name);
    const entry = await pane().findByText(output);
    const held = holdResponses(client, "/resource/retrieve");
    fireEvent.click(entry);
    await held.responded;
    fireEvent.click(screen.getByRole("button", { name: "Tree" }));
    await screen.findByRole("treeitem", { name: new RegExp(input.name) });
    expect(pane().getByText("Select a channel to see what uses it.")).toBeVisible();
    await act(async () => held.release());
    fireEvent.click(
      await screen.findByRole("treeitem", { name: new RegExp(input.name) }),
    );
    expect(await pane().findByText(output)).toBeVisible();
    expect(screen.queryByDisplayValue(output)).toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it.each(["hide", "close", "switch", "select", "delete", "refresh"] as const)(
    "should discard the held open after %s",
    async (reason) => {
      const { client, input, other, select, panelKey, nextClient, store, tabKey } =
        await openExplorer("list");
      const writer = await createReadTask(client, [input.key]);
      await select(input.name);
      const entry = await pane().findByText(writer.name);
      let first = true;
      const held = holdResponses(client, (target) => {
        if (!first || target !== "/resource/retrieve") return false;
        first = false;
        return true;
      });
      fireEvent.click(entry);
      expect(pane().queryByText(writer.name)).toBeNull();
      expect(pane().queryByText("Loading uses…")).toBeNull();
      await held.responded;
      expect(await pane().findByText("Loading uses…")).toBeVisible();
      expect(pane().queryByText(writer.name)).toBeNull();
      switch (reason) {
        case "refresh":
          fireEvent.click(pane().getByRole("button", { name: "Refresh uses" }));
          break;
        case "hide":
          store.dispatch(Session.Panel.clearSelected({}));
          await waitFor(() =>
            expect(screen.queryByLabelText("Channel inspector")).toBeNull(),
          );
          store.dispatch(Session.Panel.select({ key: panelKey }));
          await screen.findByLabelText("Channel inspector");
          break;
        case "close":
          toggle();
          expect(screen.queryByLabelText("Channel inspector")).toBeNull();
          toggle();
          break;
        case "switch":
          await nextClient.panels.retrieve(panelKey);
          await act(async () => {
            fireEvent.click(screen.getByRole("button", { name: "Switch client" }));
          });
          await screen.findByRole("listitem", { name: input.name });
          await screen.findByLabelText("Channel inspector");
          if (pane().queryByText("Select a channel to see what uses it.") != null)
            await select(input.name);
          break;
        case "select":
          await select(other.name);
          await pane().findByText("2 channels selected");
          await select(other.name);
          break;
        case "delete":
          await nextClient.tasks.delete(writer.key);
          break;
      }
      if (reason === "delete") await pane().findByText("Nothing uses this channel.");
      else await pane().findByText(writer.name);
      await act(async () => held.release());
      const doc = await createTestClient().panels.retrieve(panelKey);
      expect(Session.Panel.selectSelectedTabs(store.getState(), panelKey)).toEqual([
        tabKey,
      ]);
      expect(
        panel.findTabByResource(doc.root, task.resourceID(writer.key)),
      ).toBeUndefined();
    },
  );
});
