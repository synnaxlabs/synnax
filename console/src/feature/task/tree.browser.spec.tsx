// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, task } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { NI } from "@/feature/ni";
import { ProbeMosaic, probeText } from "@/feature/panel/testutil";
import { Task } from "@/feature/task";
import { Tree } from "@/platform/tree";
import { findTreeRow, renderLiveTree } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  type CaptureStatusesProps,
  getBySelector,
  resolveFocusedTab,
} from "@/testutil";

const client = createTestClient();

describe("task tree item", () => {
  /** Renders the tree row of a new task, and drops it on the layout with no panel. */
  const dropOnEmptyLayout = async (project?: project.Key) => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const t = await rack.createTask({
      name: uniqueName("task"),
      type: NI.Task.ANALOG_READ_TYPE,
      config: {},
      project,
    });
    onTestFinished(async () => {
      await client.tasks.delete([t.key]);
      await client.racks.delete([rack.key]);
    });
    const onStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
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
      extra: (
        <>
          <ProbeMosaic types={["task"]} tabs={Task.TABS} />
          <CaptureStatuses onStatuses={onStatuses} />
        </>
      ),
    });
    await screen.findByText("Create panel");
    await userEvent.dragAndDrop(
      await findTreeRow(t.name),
      getBySelector(document, ".console-mosaic--empty"),
    );
    return { t, store, onStatuses };
  };

  it("should open a task dropped on the layout as its tab", async () => {
    const { t, store } = await dropOnEmptyLayout();
    expect(await screen.findByText(probeText(t.key))).toBeTruthy();
    const tab = await resolveFocusedTab(store, client);
    expect(tab).toMatchObject({
      variant: "resource",
      resource: task.resourceID(t.key),
    });
  });

  it("should create no panel for a dropped task of another project", async () => {
    const other = await createPanelProject(client);
    const { store, onStatuses } = await dropOnEmptyLayout(other);
    await waitFor(() => expect(onStatuses.mock.lastCall?.[0]).toHaveLength(1));
    expect(onStatuses.mock.lastCall?.[0][0]).toMatchObject({
      message: "Failed to open tab",
      description:
        "What you dropped belongs to another project. Open it from its toolbar to " +
        "switch to that project.",
    });
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
    const open = Session.Project.selectSelected(store.getState());
    expect(open).not.toBe(other);
    expect(await client.panels.retrieve({ projects: [open] })).toEqual([]);
  });
});
