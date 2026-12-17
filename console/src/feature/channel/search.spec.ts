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
  color,
  DataType,
  lineplot,
  log,
  panel,
  project,
  type resource,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createPanelProject,
  createTestClient,
  newIndexedPair,
} from "@synnaxlabs/client/testutil";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { focusResource } from "@/platform/panel/testutil";
import { renderPane, renderRows } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  createTestClientWithGrants,
  resolveFocusedTab,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const createChannel = async (overrides: Partial<channelClient.New> = {}) =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
    ...overrides,
  });

const SearchListItem = Channel.SEARCH_LIST_ITEMS.channel;

const renderSearchItem = async (item: resource.Resource, as = client) =>
  await renderRows({ client: as, listItem: SearchListItem, items: [item] });

// Opens a log in a panel of a new project and focuses its tab.
const focusLog = async (store: TestStore): Promise<log.Key> => {
  const proj = await client.projects.create({ name: uniqueName("proj") });
  const doc = await client.logs.create({ project: proj.key, name: uniqueName("log") });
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
    Session.Panel.internalSelectTab({ key: pan.key, tabKey, otherTabKeys: [tabKey] }),
  );
  return doc.key;
};

const channelsOf = async (key: log.Key): Promise<channelClient.Key[]> =>
  (await client.logs.retrieve(key)).channels.map((e) => e.channel);

const rowTexts = (): Array<string | null> =>
  screen.getAllByRole("option").map((row) => row.textContent);

// A row reads its name, its folders, then the kind and data type of its channel.
const rowText = (name: string, folder: string, ch: channelClient.Channel): string => {
  const kind = PChannel.resolveKindName(ch.payload) ?? "";
  return `${name}${folder}${kind}${ch.dataType.toString()}`;
};

describe("channel/search", () => {
  it("shows the folder path after the name, so two channels of one name differ", async () => {
    const outer = await createChannelGroup(client);
    const inner = await createChannelGroup(client, outer);
    const other = await createChannelGroup(client);
    const [nested, sibling] = await Promise.all([
      createChannel({ group: inner.key }),
      createChannel({ group: other.key }),
    ]);
    const name = uniqueName("pt");
    await renderRows({
      client,
      listItem: SearchListItem,
      items: [
        createResource(channelClient.resourceID(nested.key), name),
        createResource(channelClient.resourceID(sibling.key), name),
      ],
    });
    await waitFor(() =>
      expect(rowTexts()).toEqual([
        rowText(name, `${outer.name}.${inner.name}`, nested),
        rowText(name, other.name, sibling),
      ]),
    );
  });

  it("shows no folder for a channel at the top", async () => {
    const folder = await createChannelGroup(client);
    const [top, inFolder] = await Promise.all([
      createChannel(),
      createChannel({ group: folder.key }),
    ]);
    await renderRows({
      client,
      listItem: SearchListItem,
      items: [
        createResource(channelClient.resourceID(top.key), top.name),
        createResource(channelClient.resourceID(inFolder.key), inFolder.name),
      ],
    });
    await waitFor(() =>
      expect(rowTexts()).toEqual([
        rowText(top.name, "", top),
        rowText(inFolder.name, folder.name, inFolder),
      ]),
    );
  });

  it("creates a line plot for the selection when no plot is focused", async () => {
    const [, ch] = await newIndexedPair(client);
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
    const [, ch] = await newIndexedPair(client);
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

  it("creates a log for a virtual channel that no calculation writes", async () => {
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

  it("adds a persisted channel to the focused log", async () => {
    const [, ch] = await newIndexedPair(client);
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    const key = await focusLog(store);
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    await waitFor(async () => expect(await channelsOf(key)).toContain(ch.key));
  });

  it("opens a line plot when the user cannot edit the focused log", async () => {
    const EDITED = [
      lineplot.TYPE_RESOURCE_ID,
      panel.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
    ];
    const [, ch] = await newIndexedPair(client);
    const editor = await createTestClientWithGrants(client, {
      retrieve: [
        channelClient.TYPE_RESOURCE_ID,
        color.TYPE_RESOURCE_ID,
        log.TYPE_RESOURCE_ID,
        ...EDITED,
      ],
      create: EDITED,
      update: EDITED,
    });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
      editor,
    );
    const key = await focusLog(store);
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.type === "lineplot",
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    const plot = await client.lineplots.retrieve(tab.resource.key);
    expect(plot.channels.y1).toContain(ch.key);
    expect(await channelsOf(key)).toEqual([]);
  });

  it("creates a line plot for a calculated channel", async () => {
    const ch = await createTestCalculatedChannel(client);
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

  it("creates a log for a stored string channel", async () => {
    const [, ch] = await newIndexedPair(client, DataType.STRING);
    const proj = await client.projects.create({ name: uniqueName("proj") });
    const store = await renderSearchItem(
      createResource(channelClient.resourceID(ch.key), ch.name),
    );
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("log");
    expect(await channelsOf(tab.resource.key)).toContain(ch.key);
  });
});

describe("channel/search pane", () => {
  const renderChannelPane = async (ch: channelClient.Channel, as = client) =>
    await renderPane({
      client: as,
      listItem: SearchListItem,
      item: createResource(channelClient.resourceID(ch.key), ch.name),
    });

  it("should plot a channel that stores data against an index", async () => {
    const [, ch] = await newIndexedPair(client);
    await renderChannelPane(ch);
    // The kind shows once the channel loads, and the labels depend on the channel.
    expect(await screen.findByText("Data")).toBeTruthy();
    expect(screen.getByText("Plot")).toBeTruthy();
    expect(screen.getByText("New plot")).toBeTruthy();
  });

  it("should log a virtual channel with no expression", async () => {
    await renderChannelPane(await createChannel({ isIndex: false, virtual: true }));
    expect(await screen.findByText("Log")).toBeTruthy();
    expect(screen.getByText("New log")).toBeTruthy();
  });

  it("should add the channel to the focused line plot", async () => {
    const [, ch] = await newIndexedPair(client);
    const plot = await client.lineplots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const store = await renderChannelPane(ch);
    await act(async () => {
      await focusResource(client, store, lineplot.resourceID(plot.key));
    });
    fireEvent.click(await screen.findByText("Add to plot"));
    await waitFor(async () =>
      expect((await client.lineplots.retrieve(plot.key)).channels.y1).toContain(ch.key),
    );
  });

  it("should show the description before the index", async () => {
    const index = await createChannel();
    const ch = await createChannel({
      isIndex: false,
      dataType: DataType.FLOAT32,
      index: index.key,
      description: "Pressure at the inlet",
    });
    await renderChannelPane(ch);
    const description = await screen.findByText("Pressure at the inlet");
    const indexed = screen.getByText(`Indexed by ${index.name}`);
    expect(
      description.compareDocumentPosition(indexed) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should add a plottable channel to the focused log", async () => {
    const [, ch] = await newIndexedPair(client);
    const doc = await client.logs.create({
      project: await createPanelProject(client),
      name: uniqueName("log"),
    });
    const store = await renderChannelPane(ch);
    await act(async () => {
      await focusResource(client, store, log.resourceID(doc.key));
    });
    fireEvent.click(await screen.findByText("Add to log"));
    await waitFor(async () => expect(await channelsOf(doc.key)).toContain(ch.key));
  });

  it("should open a new log for a string channel when the focused log is read-only", async () => {
    const [, ch] = await newIndexedPair(client, DataType.STRING);
    const proj = await createPanelProject(client);
    const doc = await client.logs.create({ project: proj, name: uniqueName("log") });
    const EDITED = [panel.TYPE_RESOURCE_ID, project.TYPE_RESOURCE_ID];
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [channelClient.TYPE_RESOURCE_ID, log.TYPE_RESOURCE_ID, ...EDITED],
      create: [log.TYPE_RESOURCE_ID, ...EDITED],
      update: EDITED,
    });
    const store = await renderChannelPane(ch, viewer);
    await act(async () => {
      await focusResource(client, store, log.resourceID(doc.key));
    });
    // The new log goes in the selected project.
    store.dispatch(Session.Project.select(proj));
    fireEvent.click(await screen.findByText("Log"));
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) =>
        t.variant === "resource" &&
        t.resource.type === "log" &&
        t.resource.key !== doc.key,
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(await channelsOf(tab.resource.key)).toContain(ch.key);
    expect(await channelsOf(doc.key)).toEqual([]);
  });

  it("should not rename a built-in channel", async () => {
    const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
    await renderChannelPane(builtin);
    const kind = PChannel.resolveKindName(builtin.payload) ?? "Data";
    expect(await screen.findByText(kind)).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should not rename a channel without update access", async () => {
    const [, ch] = await newIndexedPair(client);
    const restricted = await createTestClientWithGrants(client, {
      retrieve: [channelClient.TYPE_RESOURCE_ID],
    });
    await renderChannelPane(ch, restricted);
    expect(await screen.findByText("Data")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });
});
