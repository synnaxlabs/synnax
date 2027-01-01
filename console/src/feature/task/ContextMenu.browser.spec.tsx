// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, task } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import type { record } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { NI } from "@/feature/ni";
import { Task } from "@/feature/task";
import { createBoundArc } from "@/platform/arc/testutil";
import { Link } from "@/platform/link";
import { renderResourceMenu } from "@/platform/tree/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createConsoleWrapper, openSubmenu, renderSuspended } from "@/testutil";

const client = createTestClient();

const createTask = async (config: record.Unknown = {}): Promise<task.Task> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  return await rack.createTask({
    name: uniqueName("task"),
    type: NI.Task.ANALOG_READ_TYPE,
    config,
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
      "Copy",
      "Delete",
    ])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should copy a link to the task", async () => {
    const writeText = stubClipboardWriteText();
    const core = createCore("Alpha", { clusterKey: "cluster-1" });
    const t = await createTask();
    const { wrapper } = await createConsoleWrapper({
      client,
      preloadedState: createCoreState([core], core.key),
    });
    await renderSuspended(
      <Task.RegistryProvider registry={Task.REGISTRY}>
        <Task.ContextMenu keys={[t.key]} />
      </Task.RegistryProvider>,
      { wrapper },
    );
    const copy = await openSubmenu("Copy");
    fireEvent.click(within(copy).getByRole("menuitem", { name: "Link" }));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        Link.create("cluster-1", task.resourceID(t.key)),
      ),
    );
  });

  it("should copy the configuration of the task as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const config = { sampleRate: 10, channels: [] };
    const t = await createTask(config);
    await renderMenu(<Task.ContextMenu keys={[t.key]} />);
    const copy = await openSubmenu("Copy");
    fireEvent.click(within(copy).getByRole("menuitem", { name: "Configuration JSON" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(writeText.mock.calls[0][0])).toMatchObject({
      sample_rate: 10,
      channels: [],
    });
  });

  it("should copy the whole task as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const t = await createTask({ sampleRate: 10, channels: [] });
    await renderMenu(<Task.ContextMenu keys={[t.key]} />);
    const copy = await openSubmenu("Copy");
    fireEvent.click(within(copy).getByRole("menuitem", { name: "JSON" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(writeText.mock.calls[0][0])).toMatchObject({
      key: t.key,
      name: t.name,
      type: NI.Task.ANALOG_READ_TYPE,
      config: { sample_rate: 10, channels: [] },
    });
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
    expect(await screen.findByText("Copy")).toBeTruthy();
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
