// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { NI } from "@/feature/ni";
import { ProbeMosaic, probeText } from "@/feature/panel/testutil";
import { Task } from "@/feature/task";
import { Tree } from "@/platform/tree";
import { findTreeRow, renderLiveTree } from "@/platform/tree/testutil";
import { getBySelector, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("task tree item", () => {
  it("should open a task dropped on the layout as its tab", async () => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const t = await rack.createTask({
      name: uniqueName("task"),
      type: NI.Task.ANALOG_READ_TYPE,
      config: {},
    });
    onTestFinished(async () => {
      await client.tasks.delete([t.key]);
      await client.racks.delete([rack.key]);
    });
    const { store } = await renderLiveTree({
      client,
      root: task.TYPE_RESOURCE_ID,
      items: Task.TREE_ITEMS,
      listRoot: (c) => [
        Tree.createSource(
          c.tasks,
          { where: { key: { in: [t.key] } } },
          Tree.toResource("task"),
        ),
      ],
      extra: <ProbeMosaic types={["task"]} />,
    });
    await screen.findByText("Create panel");
    fireEvent.dragStart(await findTreeRow(t.name), {
      dataTransfer: new DataTransfer(),
    });
    fireEvent.drop(getBySelector(document, ".console-mosaic--empty"), {
      dataTransfer: new DataTransfer(),
    });
    expect(await screen.findByText(probeText(t.key))).toBeTruthy();
    const tab = await resolveFocusedTab(store, client);
    expect(tab).toMatchObject({
      variant: "resource",
      resource: task.resourceID(t.key),
    });
  });
});
