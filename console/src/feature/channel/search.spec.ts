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
  log,
  panel,
  project,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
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
    ...overrides,
  });

const SearchListItem = Channel.SEARCH_LIST_ITEMS.channel;

// Opens a log in a panel of a new project and focuses its tab.
const focusLog = async (store: TestStore): Promise<log.Key> => {
  const proj = await client.projects.create({ name: uniqueName("proj") });
  const doc = await client.logs.create({ project: proj.key, name: uniqueName("log") });
  store.dispatch(Session.Project.select(proj.key));
  await act(async () => {
    await focusResource(client, store, log.resourceID(doc.key), doc.project);
  });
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
  it("shows the folder path after the name, so channels of one name differ", async () => {
    const outer = await createChannelGroup(client);
    const inner = await createChannelGroup(client, outer);
    const other = await createChannelGroup(client);
    const [nested, sibling, top] = await Promise.all([
      createChannel({ group: inner.key }),
      createChannel({ group: other.key }),
      createChannel(),
    ]);
    const name = uniqueName("pt");
    await renderRows({
      client,
      listItem: SearchListItem,
      items: [nested, sibling, top].map(({ key }) =>
        createResource(channelClient.resourceID(key), name),
      ),
    });
    await waitFor(() =>
      expect(rowTexts()).toEqual([
        rowText(name, `${outer.name}.${inner.name}`, nested),
        rowText(name, other.name, sibling),
        rowText(name, "", top),
      ]),
    );
  });

  it("opens the channel on a click", async () => {
    const ch = await newStoredChannel(client);
    const proj = await client.projects.create({ name: uniqueName("proj") });
    const store = await renderRows({
      client,
      listItem: SearchListItem,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("lineplot");
    const plot = await client.linePlots.retrieve(tab.resource.key);
    expect(plot.channels.y1).toContain(ch.key);
  });
});

// The pane of a channel that opens in a plot draws, so its specs need a browser.
describe("channel/search pane", () => {
  const renderChannelPane = async (ch: channelClient.Channel, as = client) =>
    await renderPane({
      client: as,
      listItem: SearchListItem,
      item: createResource(channelClient.resourceID(ch.key), ch.name),
    });

  it("should log a virtual channel with no expression", async () => {
    await renderChannelPane(await createChannel({ virtual: true }));
    expect(await screen.findByText("Log")).toBeTruthy();
    expect(screen.getByText("New log")).toBeTruthy();
  });

  it("should offer a new video view for a video channel, even with a log in focus", async () => {
    const ch = await createChannel({
      dataType: DataType.VIDEO,
      virtual: true,
    });
    const store = await renderChannelPane(ch);
    await focusLog(store);
    expect(await screen.findByText("Video")).toBeTruthy();
    expect(screen.getByText("New video")).toBeTruthy();
    expect(screen.queryByText("Add to log")).toBeNull();
  });

  it("should open a new log for a string channel when the focused log is read-only", async () => {
    const ch = await newStoredChannel(client, DataType.STRING);
    const EDITED = [panel.TYPE_RESOURCE_ID, project.TYPE_RESOURCE_ID];
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [channelClient.TYPE_RESOURCE_ID, log.TYPE_RESOURCE_ID, ...EDITED],
      create: [log.TYPE_RESOURCE_ID, ...EDITED],
      update: EDITED,
    });
    const store = await renderChannelPane(ch, viewer);
    const focused = await focusLog(store);
    fireEvent.click(await screen.findByText("Log"));
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) =>
        t.variant === "resource" &&
        t.resource.type === "log" &&
        t.resource.key !== focused,
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(await channelsOf(tab.resource.key)).toContain(ch.key);
    expect(await channelsOf(focused)).toEqual([]);
  });
});
