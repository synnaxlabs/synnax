// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import {
  createPanelProject,
  createTestClient,
  failRequests,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import { describeOpenTab, renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

describeOpenTab({
  type: "lineplot",
  noun: "plot",
  resourceID: lineplot.resourceID,
  listItems: LinePlot.SEARCH_LIST_ITEMS,
});

describe("lineplot/search pane", () => {
  it("should show the project of the plot after its facts", async () => {
    const client = createTestClient();
    const project = await client.projects.create({ name: uniqueName("project") });
    const plot = await client.linePlots.create({
      project: project.key,
      name: uniqueName("plot"),
    });
    await renderPane({
      client,
      listItem: LinePlot.SEARCH_LIST_ITEMS.lineplot,
      item: createResource(lineplot.resourceID(plot.key), plot.name),
    });
    const name = await screen.findByText(project.name);
    const facts = screen.getByText("No channels");
    expect(
      facts.compareDocumentPosition(name) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should show a failed read in place of the facts, under the head and over the actions", async () => {
    const client = createTestClient();
    const plot = await client.linePlots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const onCaughtError = vi.fn();
    await renderPane({
      client: await createTestClientWithGrants(client),
      listItem: LinePlot.SEARCH_LIST_ITEMS.lineplot,
      item: createResource(lineplot.resourceID(plot.key), plot.name),
      onCaughtError,
    });
    expect(await screen.findByText("Failed to load details")).toBeTruthy();
    expect(screen.getByText(/access denied/)).toBeTruthy();
    expect(screen.getByText(plot.name)).toBeTruthy();
    expect(screen.getByText("Open")).toBeTruthy();
    expect(onCaughtError).toHaveBeenCalledOnce();
  });

  it("should name the Core, not the text of the browser, when it does not answer", async () => {
    const client = createTestClient();
    const plot = await client.linePlots.create({
      project: await createPanelProject(client),
      name: uniqueName("plot"),
    });
    const reader = createTestClient();
    failRequests(
      reader,
      (target) => target.startsWith("/lineplot"),
      new Unreachable({
        message: "Cannot reach Core at localhost:9090",
        cause: new TypeError("Failed to fetch"),
      }),
    );
    await renderPane({
      client: reader,
      listItem: LinePlot.SEARCH_LIST_ITEMS.lineplot,
      item: createResource(lineplot.resourceID(plot.key), plot.name),
      onCaughtError: vi.fn(),
    });
    expect(await screen.findByText("Cannot reach Core at localhost:9090")).toBeTruthy();
    expect(screen.queryByText(/Failed to fetch/)).toBeNull();
  });
});
