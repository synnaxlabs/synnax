// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import { findLastButton } from "@/platform/modals/testutil";
import { renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";

describe("lineplot/search rename", () => {
  it("should show a taken name in the rename dialog and rename to a free one", async () => {
    const client = createTestClient();
    const project = await createPanelProject(client);
    const create = async () =>
      await client.linePlots.create({ project, name: uniqueName("plot") });
    const [plot, taken] = [await create(), await create()];
    await renderPane({
      client,
      listItem: LinePlot.SEARCH_LIST_ITEMS.lineplot,
      item: createResource(lineplot.resourceID(plot.key), plot.name),
    });
    fireEvent.click(await screen.findByText("Rename"));
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: taken.name } });
    fireEvent.click(findLastButton("Save"));
    await screen.findByText(new RegExp(`^A .*plot named ${taken.name} already exists`));
    const name = uniqueName("free");
    fireEvent.change(input, { target: { value: name } });
    await waitFor(() =>
      expect(findLastButton("Save").getAttribute("aria-disabled")).toBeNull(),
    );
    fireEvent.click(findLastButton("Save"));
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(plot.key)).name).toBe(name);
  });
});
