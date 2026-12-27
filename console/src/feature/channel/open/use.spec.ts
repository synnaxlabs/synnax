// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  color,
  DataType,
  lineplot,
  log,
  panel,
  project,
  type Synnax,
} from "@synnaxlabs/client";
import {
  createPanelProject,
  createTestClient,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Open } from "@/feature/channel/open";
import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { focusResource } from "@/platform/panel/testutil";
import { createResource } from "@/platform/tree/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  resolveFocusedTab,
  resolvePendingOpen,
  selectTestProject,
} from "@/testutil";

const client = createTestClient();

const createVirtual = async (dataType: DataType = DataType.FLOAT32) =>
  await client.channels.create({ name: uniqueName("ch"), dataType, virtual: true });

/** Creates a channel in a new project, which no spec selects. */
const createForeign = async (dataType: DataType) =>
  await client.channels.create({
    name: uniqueName("foreign"),
    dataType,
    virtual: dataType.equals(DataType.VIDEO),
    project: await createPanelProject(client),
  });

const plotted = async (key: lineplot.Key): Promise<channel.Key[]> =>
  (await client.linePlots.retrieve(key)).channels.y1;

const logged = async (key: log.Key): Promise<channel.Key[]> =>
  (await client.logs.retrieve(key)).channels.map((c) => c.channel);

/** Renders the hook as a user, with a new project selected. */
const renderOpen = async (as: Synnax = client) => {
  const { wrapper, store } = await createConsoleWrapper({ client: as });
  await selectTestProject(store, client);
  const analytics = createTestSink();
  const { result } = renderHook(Open.use, {
    wrapper: wrapWithSink(wrapper, analytics),
  });
  const open = (ch: channel.Channel, options?: Open.OpenOptions): void =>
    act(() => {
      result.current(createResource(channel.resourceID(ch.key), ch.name), options);
    });
  /** Waits for a focused view of the type other than old, and returns its key. */
  const findView = async (type: string, old?: string): Promise<string> => {
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) =>
        t.variant === "resource" && t.resource.type === type && t.resource.key !== old,
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    return tab.resource.key;
  };
  return { store, analytics, open, findView };
};

describe("Open.use", () => {
  it.each([
    ["stored", async () => await newStoredChannel(client)],
    ["calculated", async () => await createTestCalculatedChannel(client)],
  ])("should open a %s channel in a new line plot", async (_, create) => {
    const ch = await create();
    const { analytics, open, findView } = await renderOpen();
    open(ch);
    const key = await findView("lineplot");
    expect((await client.linePlots.retrieve(key)).name).toBe("Line plot");
    expect(await plotted(key)).toEqual([ch.key]);
    expect(analytics.capture).toHaveBeenCalledWith("plot_created", {});
  });

  it.each([
    ["virtual", async () => await createVirtual()],
    ["timestamp", async () => await newStoredChannel(client, DataType.TIMESTAMP)],
    ["stored string", async () => await newStoredChannel(client, DataType.STRING)],
  ])("should open a %s channel in a new log", async (_, create) => {
    const ch = await create();
    const { open, findView } = await renderOpen();
    open(ch);
    const key = await findView("log");
    const opened = await client.logs.retrieve(key);
    expect(opened.name).toBe("Log");
    expect(opened.timestampPrecision).toBe(3);
    expect(await logged(key)).toEqual([ch.key]);
  });

  it("should open a video channel in a video view, even with a log in focus", async () => {
    const camera = await createVirtual(DataType.VIDEO);
    const { open, findView } = await renderOpen();
    open(await createVirtual());
    await findView("log");
    open(camera);
    const opened = await client.videos.retrieve(await findView("video"));
    expect(opened.channel).toBe(camera.key);
  });

  it("should add to the focused plot, and create a new one with newView", async () => {
    const data = await newStoredChannel(client);
    const other = await newStoredChannel(client);
    const { open, findView } = await renderOpen();
    open(data);
    const first = await findView("lineplot");
    open(other);
    await waitFor(async () =>
      expect(await plotted(first)).toEqual([data.key, other.key]),
    );
    open(other, { newView: true });
    expect(await plotted(await findView("lineplot", first))).toEqual([other.key]);
  });

  it("should add virtual and stored channels to the focused log", async () => {
    const first = await createVirtual();
    const { open, findView } = await renderOpen();
    open(first);
    const key = await findView("log");
    const keys = [first.key];
    for (const ch of [await createVirtual(), await newStoredChannel(client)]) {
      open(ch);
      keys.push(ch.key);
      await waitFor(async () => expect(await logged(key)).toEqual(keys));
    }
  });

  it("should open a line plot when the user cannot edit the focused log", async () => {
    const EDITED = [
      lineplot.TYPE_RESOURCE_ID,
      panel.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
    ];
    const ch = await newStoredChannel(client);
    const editor = await createTestClientWithGrants(client, {
      retrieve: [
        channel.TYPE_RESOURCE_ID,
        color.TYPE_RESOURCE_ID,
        log.TYPE_RESOURCE_ID,
        ...EDITED,
      ],
      create: EDITED,
      update: EDITED,
    });
    const { store, open, findView } = await renderOpen(editor);
    const { key: proj } = await client.projects.create({ name: uniqueName("proj") });
    const { key } = await client.logs.create({
      project: proj,
      name: uniqueName("log"),
    });
    await act(async () => {
      await focusResource(client, store, log.resourceID(key), proj);
    });
    open(ch);
    expect(await plotted(await findView("lineplot"))).toEqual([ch.key]);
    expect(await logged(key)).toEqual([]);
  });

  it.each([
    { view: "plot", type: "lineplot", dataType: DataType.FLOAT32 },
    { view: "log", type: "log", dataType: DataType.TIMESTAMP },
    { view: "video", type: "video", dataType: DataType.VIDEO },
  ])(
    "should open a channel of another project in a $view of that project",
    async ({ type, dataType }) => {
      const ch = await createForeign(dataType);
      const { store, open } = await renderOpen();
      open(ch);
      const pending = await resolvePendingOpen(store);
      expect(pending.project).toEqual(ch.project);
      expect(pending.resource.type).toEqual(type);
    },
  );

  it("should not add a channel of another project to the focused plot", async () => {
    const data = await newStoredChannel(client);
    const foreign = await createForeign(DataType.FLOAT32);
    const { store, open, findView } = await renderOpen();
    open(data);
    const focused = await findView("lineplot");
    open(foreign);
    const { resource } = await resolvePendingOpen(store);
    expect(await plotted(resource.key)).toEqual([foreign.key]);
    expect(await plotted(focused)).toEqual([data.key]);
  });
});
