// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel as channelClient, DataType, lineplot, log } from "@synnaxlabs/client";
import { createChannelGroup, createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderSearchItems } from "@/feature/channel/testutil";
import { createResource } from "@/platform/tree/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const createChannel = async (overrides: Partial<channelClient.New> = {}) =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
    ...overrides,
  });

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
    await renderSearchItems({
      client,
      items: [
        createResource(channelClient.resourceID(nested.key), name),
        createResource(channelClient.resourceID(sibling.key), name),
      ],
    });
    await screen.findByText(`${outer.name}.${inner.name}`, { exact: true });
    await screen.findByText(other.name, { exact: true });
    const items = screen.getAllByRole("option");
    expect(items.map((item) => item.textContent)).toEqual([
      `${name}${outer.name}.${inner.name}`,
      `${name}${other.name}`,
    ]);
  });

  it("shows no folder for a channel at the top", async () => {
    const folder = await createChannelGroup(client);
    const [top, inFolder] = await Promise.all([
      createChannel(),
      createChannel({ group: folder.key }),
    ]);
    await renderSearchItems({
      client,
      items: [
        createResource(channelClient.resourceID(top.key), top.name),
        createResource(channelClient.resourceID(inFolder.key), inFolder.name),
      ],
    });
    await screen.findByText(folder.name, { exact: true });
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
    const store = await renderSearchItems({
      client,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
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
    const store = await renderSearchItems({
      client,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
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
    const store = await renderSearchItems({
      client,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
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
    const store = await renderSearchItems({
      client,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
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
    const store = await renderSearchItems({
      client,
      items: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText(ch.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("lineplot");
    const plot = await client.lineplots.retrieve(tab.resource.key);
    expect(plot.channels.y1).toContain(ch.key);
  });
});
