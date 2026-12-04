// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel as channelClient,
  DataType,
  group,
  lineplot,
  log,
  type resource,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { createResource } from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const createChannel = async (overrides: Partial<channelClient.New> = {}) =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
    ...overrides,
  });

const SearchListItem = Channel.SEARCH_LIST_ITEMS.channel;
if (SearchListItem == null) throw new Error("channel SearchListItem is not defined");

const renderSearchItem = async (...items: resource.Resource[]) => {
  const Harness = (): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({
      data: items,
    });
    return (
      <Select.Frame<string, resource.Resource>
        {...staticProps}
        value={undefined}
        onChange={() => {}}
      >
        {items.map((item, i) => (
          <SearchListItem key={item.key} itemKey={item.key} index={i} />
        ))}
      </Select.Frame>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({ client });
  render(<Harness />, { wrapper });
  return store;
};

const createFolder = async (parent?: group.Group): Promise<group.Group> =>
  await client.groups.create(
    parent == null
      ? { name: uniqueName("folder"), scope: "channel" }
      : { name: uniqueName("folder"), parent: group.resourceID(parent.key) },
  );

/** @returns the search item that shows the folder, with the text of its name. */
const findItemOfFolder = async (folder: string): Promise<HTMLElement> => {
  const item = (await screen.findByText(folder, { exact: true })).closest<HTMLElement>(
    "[role='option']",
  );
  if (item == null) throw new Error(`no search item shows the folder ${folder}`);
  return item;
};

describe("channel/search", () => {
  it("shows the folder path after the name, so two channels of one name differ", async () => {
    const outer = await createFolder();
    const inner = await createFolder(outer);
    const other = await createFolder();
    const [nested, sibling] = await Promise.all([
      createChannel({ group: inner.key }),
      createChannel({ group: other.key }),
    ]);
    const name = uniqueName("pt");
    await renderSearchItem(
      createResource(channelClient.resourceID(nested.key), name),
      createResource(channelClient.resourceID(sibling.key), name),
    );
    const nestedItem = await findItemOfFolder(`${outer.name}.${inner.name}`);
    const siblingItem = await findItemOfFolder(other.name);
    expect(nestedItem).not.toBe(siblingItem);
    expect(within(nestedItem).getByText(name, { exact: true })).toBeDefined();
    expect(within(siblingItem).getByText(name, { exact: true })).toBeDefined();
  });

  it("shows no folder for a channel at the top", async () => {
    const folder = await createFolder();
    const [top, inFolder] = await Promise.all([
      createChannel(),
      createChannel({ group: folder.key }),
    ]);
    await renderSearchItem(
      createResource(channelClient.resourceID(top.key), top.name),
      createResource(channelClient.resourceID(inFolder.key), inFolder.name),
    );
    await findItemOfFolder(folder.name);
    const items = screen.getAllByRole("option");
    expect(items.map((item) => item.textContent)).toEqual([
      top.name,
      `${inFolder.name}${folder.name}`,
    ]);
  });

  it("creates a line plot for the selection when no plot is focused", async () => {
    const ch = await createChannel();
    const proj = await client.projects.create({
      name: uniqueName("proj"),
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("lineplot");
    const plot = await client.lineplots.retrieve(tab.resource.key);
    expect(plot.name).toBe("Line plot");
    expect(plot.channels.y1).toContain(ch.key);
  });

  it("adds the selection to the focused line plot", async () => {
    const ch = await createChannel();
    const proj = await client.projects.create({
      name: uniqueName("proj"),
    });
    const plot = await client.lineplots.create({
      project: proj.key,
      name: uniqueName("plot"),
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    const tabKey = uuid.create();
    const pan = await client.panels.create({
      name: uniqueName("panel"),
      project: proj.key,
      root: {
        variant: "leaf",
        tabs: [
          { variant: "resource", key: tabKey, resource: lineplot.resourceID(plot.key) },
        ],
      },
    });
    store.dispatch(Session.Project.select(proj.key));
    store.dispatch(Session.Panel.select({ key: pan.key }));
    store.dispatch(
      Session.Panel.internalSelectTab({
        key: pan.key,
        tabKey,
        otherTabKeys: [tabKey],
      }),
    );
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    await waitFor(async () => {
      const { channels } = await client.lineplots.retrieve(plot.key);
      expect(channels.y1).toContain(ch.key);
    });
  });

  it("creates a log for a virtual channel without an expression", async () => {
    const ch = await createChannel({ isIndex: false, virtual: true });
    const proj = await client.projects.create({
      name: uniqueName("proj"),
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("log");
    const opened = await client.logs.retrieve(tab.resource.key);
    expect(opened.name).toBe("Log");
    expect(opened.channels.map((e) => e.channel)).toContain(ch.key);
  });

  it("adds a virtual channel to the focused log", async () => {
    const ch = await createChannel({ isIndex: false, virtual: true });
    const proj = await client.projects.create({
      name: uniqueName("proj"),
    });
    const doc = await client.logs.create({
      project: proj.key,
      name: uniqueName("log"),
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    const tabKey = uuid.create();
    const pan = await client.panels.create({
      name: uniqueName("panel"),
      project: proj.key,
      root: {
        variant: "leaf",
        tabs: [{ variant: "resource", key: tabKey, resource: log.resourceID(doc.key) }],
      },
    });
    store.dispatch(Session.Project.select(proj.key));
    store.dispatch(Session.Panel.select({ key: pan.key }));
    store.dispatch(
      Session.Panel.internalSelectTab({
        key: pan.key,
        tabKey,
        otherTabKeys: [tabKey],
      }),
    );
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    await waitFor(async () => {
      const { channels } = await client.logs.retrieve(doc.key);
      expect(channels.map((e) => e.channel)).toContain(ch.key);
    });
  });

  it("creates a line plot for a calculated channel", async () => {
    const ch = await createChannel({
      isIndex: false,
      virtual: true,
      expression: "return 1",
    });
    const proj = await client.projects.create({
      name: uniqueName("proj"),
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("lineplot");
    const plot = await client.lineplots.retrieve(tab.resource.key);
    expect(plot.channels.y1).toContain(ch.key);
  });
});
