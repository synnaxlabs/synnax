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
  DataType,
  lineplot,
  log,
  type panel,
  video,
} from "@synnaxlabs/client";
import { createOldChannels, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Open } from "@/feature/channel/open";
import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { createResource } from "@/platform/tree/testutil";
import { createConsoleWrapper, resolveFocusedTab, selectTestProject } from "@/testutil";

const client = createTestClient();

const createIndexed = async () => {
  const [index] = await createOldChannels(client, [
    {
      name: uniqueName("time"),
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    },
  ]);
  const [data] = await createOldChannels(client, [
    {
      name: uniqueName("data"),
      dataType: DataType.FLOAT32,
      index: index.key,
    },
  ]);
  return { index, data };
};

const isResourceOf =
  ({ type }: { type: string }) =>
  (tab: panel.Tab): boolean =>
    tab.variant === "resource" && tab.resource.type === type;

describe("Open.viewOf", () => {
  it("should open a calculated channel in a plot", () => {
    const calculated = {
      virtual: true,
      calculated: true,
      isIndex: false,
      dataType: DataType.FLOAT32,
    };
    expect(Open.viewOf(calculated)).toBe("plot");
  });

  it("should open a virtual channel that no calculation writes in a log", () => {
    const unwritten = {
      virtual: true,
      calculated: false,
      isIndex: false,
      dataType: DataType.FLOAT32,
    };
    expect(Open.viewOf(unwritten)).toBe("log");
  });
});

describe("Open.use", () => {
  it("should report the line plot it created for a channel", async () => {
    const { data } = await createIndexed();
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    const analytics = createTestSink();
    const { result } = renderHook(Open.use, {
      wrapper: wrapWithSink(wrapper, analytics),
    });
    act(() => {
      result.current(createResource(channel.resourceID(data.key), data.name));
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("plot_created", {}),
    );
  });

  it("should open a data channel with no index in a line plot", async () => {
    const data = await client.channels.create({
      name: uniqueName("free"),
      dataType: DataType.FLOAT32,
    });
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    const { result } = renderHook(Open.use, { wrapper });
    act(() => {
      result.current(createResource(channel.resourceID(data.key), data.name));
    });
    await resolveFocusedTab(store, client, isResourceOf(lineplot.TYPE_RESOURCE_ID));
  });

  it.each([
    ["an index", async () => (await createIndexed()).index],
    [
      "a timestamp channel that is not an index",
      async () =>
        await client.channels.create({
          name: uniqueName("stamp"),
          dataType: DataType.TIMESTAMP,
        }),
    ],
  ])("should open %s in a log", async (_, create) => {
    const ch = await create();
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    const { result } = renderHook(Open.use, { wrapper });
    act(() => {
      result.current(createResource(channel.resourceID(ch.key), ch.name));
    });
    const tab = await resolveFocusedTab(
      store,
      client,
      isResourceOf(log.TYPE_RESOURCE_ID),
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    const opened = await client.logs.retrieve({ key: tab.resource.key });
    expect(opened.channels.map((c) => c.channel)).toEqual([ch.key]);
  });

  it("should open a video channel in a video view, even with a log in focus", async () => {
    const { index } = await createIndexed();
    const camera = await client.channels.create({
      name: uniqueName("camera"),
      dataType: DataType.VIDEO,
      virtual: true,
    });
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    const { result } = renderHook(Open.use, { wrapper });
    act(() => {
      result.current(createResource(channel.resourceID(index.key), index.name));
    });
    await resolveFocusedTab(store, client, isResourceOf(log.TYPE_RESOURCE_ID));
    act(() => {
      result.current(createResource(channel.resourceID(camera.key), camera.name));
    });
    const tab = await resolveFocusedTab(
      store,
      client,
      isResourceOf(video.TYPE_RESOURCE_ID),
    );
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    const opened = await client.videos.retrieve(tab.resource.key);
    expect(opened.channel).toBe(camera.key);
  });

  it("should add to the focused plot, and create a new one with newView", async () => {
    const { data } = await createIndexed();
    const { data: other } = await createIndexed();
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    const { result } = renderHook(Open.use, { wrapper });
    act(() => {
      result.current(createResource(channel.resourceID(data.key), data.name));
    });
    const first = await resolveFocusedTab(
      store,
      client,
      isResourceOf(lineplot.TYPE_RESOURCE_ID),
    );
    if (first.variant !== "resource") throw new Error("expected a resource tab");
    act(() => {
      result.current(createResource(channel.resourceID(other.key), other.name));
    });
    await waitFor(async () => {
      const plot = await client.lineplots.retrieve({ key: first.resource.key });
      expect(plot.channels.y1).toEqual([data.key, other.key]);
    });
    act(() => {
      result.current(createResource(channel.resourceID(other.key), other.name), {
        newView: true,
      });
    });
    const second = await resolveFocusedTab(
      store,
      client,
      (tab) =>
        isResourceOf(lineplot.TYPE_RESOURCE_ID)(tab) &&
        tab.variant === "resource" &&
        tab.resource.key !== first.resource.key,
    );
    if (second.variant !== "resource") throw new Error("expected a resource tab");
    const plot = await client.lineplots.retrieve({ key: second.resource.key });
    expect(plot.channels.y1).toEqual([other.key]);
  });
});
