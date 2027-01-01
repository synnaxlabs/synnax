// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax, task } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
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

const renderMenu = async (menu: ReactElement, as: Synnax = client): Promise<void> => {
  await renderResourceMenu(
    <Task.RegistryProvider registry={Task.REGISTRY}>{menu}</Task.RegistryProvider>,
    { client: as },
  );
};

const roles = new RoleClients(client);

describe("Task.ContextMenu", () => {
  it("should act on the task from its key alone", async () => {
    const t = await createTask();
    const onRename = vi.fn();
    await renderMenu(<Task.ContextMenu keys={[t.key]} onRename={onRename} />);
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: t.key }));
    for (const item of [
      "Change handle",
      "Edit configuration",
      "Export",
      "Copy link",
      "Delete",
    ])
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

  it("should withhold Rename and Change handle from a viewer", async () => {
    const t = await createTask();
    await renderMenu(
      <Task.ContextMenu keys={[t.key]} onRename={() => {}} />,
      await roles.get("Viewer"),
    );
    expect(await screen.findByText("Copy link")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Change handle")).toBeNull();
  });

  describe("replaced items", () => {
    it("should offer Edit configuration and Plot when the surface replaces nothing", async () => {
      const t = await createTask();
      await renderMenu(<Task.ContextMenu keys={[t.key]} onRename={() => {}} />);
      expect(await screen.findByText("Edit configuration")).toBeTruthy();
      expect(screen.getByText("Plot")).toBeTruthy();
    });

    it("should leave out the items the surface replaces", async () => {
      const t = await createTask();
      await renderMenu(
        <Task.ContextMenu
          keys={[t.key]}
          onRename={() => {}}
          replacedItems={["edit", "plot"]}
        />,
      );
      // Rename needs the same grant as Edit configuration.
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit configuration")).toBeNull();
      expect(screen.queryByText("Plot")).toBeNull();
    });

    it("should pass Edit on to the menu of the Arc for the task of an Arc", async () => {
      const { task: t } = await createBoundArc(client);
      await renderMenu(
        <Task.ContextMenu
          keys={[t.key]}
          onRename={() => {}}
          replacedItems={["edit", "plot"]}
        />,
      );
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit")).toBeNull();
    });
  });
});
