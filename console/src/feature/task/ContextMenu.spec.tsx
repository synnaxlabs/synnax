// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { NI } from "@/feature/ni";
import { Task } from "@/feature/task";
import { createBoundArc } from "@/platform/arc/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";

const client = createTestClient();

const createTask = async (): Promise<task.Task> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  return await rack.createTask({
    name: uniqueName("task"),
    type: NI.Task.ANALOG_READ_TYPE,
    config: {},
  });
};

const renderMenu = async (menu: ReactElement): Promise<void> => {
  await renderResourceMenu(
    <Task.RegistryProvider registry={Task.REGISTRY}>{menu}</Task.RegistryProvider>,
    { client },
  );
};

describe("Task.ContextMenu", () => {
  it("should act on the task from its key alone", async () => {
    const t = await createTask();
    const onRename = vi.fn();
    await renderMenu(<Task.ContextMenu keys={[t.key]} onRename={onRename} />);
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: t.key }));
    for (const item of ["Edit configuration", "Export", "Copy link", "Delete"])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should be the menu of the Arc for the task of an Arc", async () => {
    const { task: t } = await createBoundArc(client);
    const onRename = vi.fn();
    await renderMenu(<Task.ContextMenu keys={[t.key]} onRename={onRename} />);
    expect(await screen.findByText("Edit")).toBeTruthy();
    expect(screen.queryByText("Edit configuration")).toBeNull();
    fireEvent.click(screen.getByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: t.key }));
  });
});
