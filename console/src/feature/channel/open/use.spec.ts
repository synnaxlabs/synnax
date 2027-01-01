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
  type resource,
  schematic,
  type Synnax,
  table,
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
  const selected = await selectTestProject(store, client);
  const analytics = createTestSink();
  const { result } = renderHook(Open.use, {
    wrapper: wrapWithSink(wrapper, analytics),
  });
  const open = (ch: channel.Channel, options?: Open.OpenOptions): void =>
    act(() => {
      result.current(createResource(channel.resourceID(ch.key), ch.name), options);
    });
  const focus = async (id: resource.ID): Promise<void> => {
    await act(async () => {
      await focusResource(client, store, id, selected);
    });
  };
  /** Waits for a focused tab of the type other than old, and returns its key. */
  const findTab = async (type: resource.Type, old?: string): Promise<string> => {
    const tab = await resolveFocusedTab(
      store,
      client,
      (t) =>
        t.variant === "resource" && t.resource.type === type && t.resource.key !== old,
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    return tab.resource.key;
  };
  const expectPage = async (ch: channel.Channel): Promise<void> =>
    expect(await findTab("channel")).toBe(ch.key.toString());
  const createPlot = async (): Promise<lineplot.Key> => {
    const { key } = await client.linePlots.create({
      project: selected,
      name: uniqueName("plot"),
    });
    await focus(lineplot.resourceID(key));
    return key;
  };
  const createLog = async (): Promise<log.Key> => {
    const { key } = await client.logs.create({
      project: selected,
      name: uniqueName("log"),
    });
    await focus(log.resourceID(key));
    return key;
  };
  return {
    store,
    selected,
    analytics,
    open,
    focus,
    findTab,
    expectPage,
    createPlot,
    createLog,
  };
};

describe("Open.use", () => {
  describe("with no plot or log in focus", () => {
    it.each([
      ["stored", async () => await newStoredChannel(client)],
      ["calculated", async () => await createTestCalculatedChannel(client)],
      ["virtual", async () => await createVirtual()],
      ["video", async () => await createVirtual(DataType.VIDEO)],
    ])("should open the page of a %s channel", async (_, create) => {
      const ch = await create();
      const { open, expectPage } = await renderOpen();
      open(ch);
      await expectPage(ch);
    });

    it("should open the page with a schematic in focus, and not change it", async () => {
      const ch = await newStoredChannel(client);
      const { selected, open, focus, expectPage } = await renderOpen();
      const { key } = await client.schematics.create({
        project: selected,
        name: uniqueName("schematic"),
      });
      const before = await client.schematics.retrieve(key);
      await focus(schematic.resourceID(key));
      open(ch);
      await expectPage(ch);
      expect(await createTestClient().schematics.retrieve(key)).toEqual(before);
    });

    it("should open the page with a table in focus, and not change it", async () => {
      const ch = await newStoredChannel(client);
      const { selected, open, focus, expectPage } = await renderOpen();
      const { key } = await client.tables.create({
        project: selected,
        name: uniqueName("table"),
      });
      const before = await client.tables.retrieve(key);
      await focus(table.resourceID(key));
      open(ch);
      await expectPage(ch);
      expect(await createTestClient().tables.retrieve(key)).toEqual(before);
    });
  });

  describe("with a plot in focus", () => {
    it("should add each channel to the plot", async () => {
      const [first, second] = [
        await newStoredChannel(client),
        await createTestCalculatedChannel(client),
      ];
      const { open, createPlot } = await renderOpen();
      const key = await createPlot();
      open(first);
      await waitFor(async () => expect(await plotted(key)).toEqual([first.key]));
      open(second);
      await waitFor(async () =>
        expect(await plotted(key)).toEqual([first.key, second.key]),
      );
    });

    it("should open the page of a channel that the plot cannot draw", async () => {
      const ch = await newStoredChannel(client, DataType.STRING);
      const { open, createPlot, expectPage } = await renderOpen();
      const key = await createPlot();
      open(ch);
      await expectPage(ch);
      expect(await plotted(key)).toEqual([]);
    });
  });

  describe("with a log in focus", () => {
    it("should add virtual and stored channels to the log", async () => {
      const { open, createLog } = await renderOpen();
      const key = await createLog();
      const keys: channel.Key[] = [];
      for (const ch of [await createVirtual(), await newStoredChannel(client)]) {
        open(ch);
        keys.push(ch.key);
        await waitFor(async () => expect(await logged(key)).toEqual(keys));
      }
    });

    it("should open the page of a video channel", async () => {
      const camera = await createVirtual(DataType.VIDEO);
      const { open, createLog, expectPage } = await renderOpen();
      const key = await createLog();
      open(camera);
      await expectPage(camera);
      expect(await logged(key)).toEqual([]);
    });
  });

  it("should open the page when the user cannot edit the view in focus", async () => {
    const EDITED = [panel.TYPE_RESOURCE_ID, project.TYPE_RESOURCE_ID];
    const ch = await newStoredChannel(client);
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [
        channel.TYPE_RESOURCE_ID,
        color.TYPE_RESOURCE_ID,
        lineplot.TYPE_RESOURCE_ID,
        log.TYPE_RESOURCE_ID,
        ...EDITED,
      ],
      create: EDITED,
      update: EDITED,
    });
    const { open, createPlot, createLog, expectPage } = await renderOpen(viewer);
    const plot = await createPlot();
    open(ch);
    await expectPage(ch);
    const doc = await createLog();
    open(ch);
    await expectPage(ch);
    expect(await plotted(plot)).toEqual([]);
    expect(await logged(doc)).toEqual([]);
  });

  it("should open the page of a channel of another project in that project", async () => {
    const ch = await createForeign(DataType.FLOAT32);
    const { store, open, createPlot } = await renderOpen();
    const key = await createPlot();
    open(ch);
    const pending = await resolvePendingOpen(store);
    expect(pending.project).toEqual(ch.project);
    expect(pending.resource).toEqual(channel.resourceID(ch.key));
    expect(await plotted(key)).toEqual([]);
  });

  describe("newView", () => {
    it.each([
      ["stored", async () => await newStoredChannel(client)],
      ["calculated", async () => await createTestCalculatedChannel(client)],
    ])("should create a line plot for a %s channel", async (_, create) => {
      const ch = await create();
      const { analytics, open, findTab, createPlot } = await renderOpen();
      const focused = await createPlot();
      open(ch, { newView: true });
      const key = await findTab("lineplot", focused);
      expect((await client.linePlots.retrieve(key)).name).toBe("Line plot");
      expect(await plotted(key)).toEqual([ch.key]);
      expect(await plotted(focused)).toEqual([]);
      expect(analytics.capture).toHaveBeenCalledWith("plot_created", {});
    });

    it.each([
      ["virtual", async () => await createVirtual()],
      ["timestamp", async () => await newStoredChannel(client, DataType.TIMESTAMP)],
      ["stored string", async () => await newStoredChannel(client, DataType.STRING)],
    ])("should create a log for a %s channel", async (_, create) => {
      const ch = await create();
      const { open, findTab } = await renderOpen();
      open(ch, { newView: true });
      const key = await findTab("log");
      const opened = await client.logs.retrieve(key);
      expect(opened.name).toBe("Log");
      expect(opened.timestampPrecision).toBe(3);
      expect(await logged(key)).toEqual([ch.key]);
    });

    it("should create a video view for a video channel", async () => {
      const camera = await createVirtual(DataType.VIDEO);
      const { open, findTab } = await renderOpen();
      open(camera, { newView: true });
      const opened = await client.videos.retrieve(await findTab("video"));
      expect(opened.channel).toBe(camera.key);
    });

    it.each([
      { view: "plot", type: "lineplot", dataType: DataType.FLOAT32 },
      { view: "log", type: "log", dataType: DataType.TIMESTAMP },
      { view: "video", type: "video", dataType: DataType.VIDEO },
    ])(
      "should create the $view for a channel of another project in that project",
      async ({ type, dataType }) => {
        const ch = await createForeign(dataType);
        const { store, open } = await renderOpen();
        open(ch, { newView: true });
        const pending = await resolvePendingOpen(store);
        expect(pending.project).toEqual(ch.project);
        expect(pending.resource.type).toEqual(type);
      },
    );
  });
});
