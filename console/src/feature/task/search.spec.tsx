// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { Task } from "@/feature/task";
import { createResource } from "@/platform/tree/testutil";
import { createConsoleWrapper, resolveFocusedTab, selectTestProject } from "@/testutil";

const client = createTestClient();

const createTask = async () => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  return await rack.createTask({
    name: uniqueName("task"),
    type: NI.Task.ANALOG_READ_TYPE,
    config: {},
  });
};

const renderPane = async (t: task.Task): Promise<void> => {
  const SearchListItem = Task.SEARCH_LIST_ITEMS.task;
  if (SearchListItem?.Pane == null) throw new Error("task search Pane is not defined");
  const { Pane } = SearchListItem;
  const item = createResource(t.resourceID, t.name);
  const Harness = (): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({
      data: [item],
    });
    return (
      <Select.Frame<string, resource.Resource>
        {...staticProps}
        value={undefined}
        onChange={() => {}}
      >
        <Task.RegistryProvider registry={Task.REGISTRY}>
          <Pane item={item} />
        </Task.RegistryProvider>
      </Select.Frame>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({ client });
  await selectTestProject(store, client);
  render(<Harness />, { wrapper });
};

describe("task/search", () => {
  it("opens the task's resource tab when the search result is selected", async () => {
    const t = await createTask();
    const item = createResource(t.resourceID, t.name);
    const SearchListItem = Task.SEARCH_LIST_ITEMS.task;
    if (SearchListItem == null) throw new Error("task SearchListItem is not defined");
    const Harness = (): ReactElement => {
      const staticProps = List.useStaticData<string, resource.Resource>({
        data: [item],
      });
      return (
        <Select.Frame<string, resource.Resource>
          {...staticProps}
          value={undefined}
          onChange={() => {}}
        >
          <Task.RegistryProvider registry={Task.REGISTRY}>
            <SearchListItem key={item.key} itemKey={item.key} index={0} />
          </Task.RegistryProvider>
        </Select.Frame>
      );
    };
    const { wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    render(<Harness />, { wrapper });
    fireEvent.click(await screen.findByText(t.name), { detail: 0 });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe("task");
    expect(tab.resource.key).toBe(t.key);
  });

  describe("pane", () => {
    it("should name the rack of a task on a rack", async () => {
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const t = await rack.createTask({
        name: uniqueName("task"),
        type: NI.Task.ANALOG_READ_TYPE,
        config: {},
      });
      await renderPane(t);
      expect(await screen.findByText(rack.name)).toBeTruthy();
      expect(document.body.querySelector(".lyra-icon--rack")).not.toBeNull();
    });

    it("should show the handle of the task", async () => {
      const t = await createTask();
      await renderPane(t);
      expect(await screen.findByRole("button", { name: t.handle })).toBeTruthy();
    });

    it("should name no rack for a draft task", async () => {
      const t = await client.tasks.create({
        name: uniqueName("task"),
        type: NI.Task.ANALOG_READ_TYPE,
        config: {},
      });
      await renderPane(t);
      await waitFor(() => expect(screen.getByText("NI analog read task")).toBeTruthy());
      expect(document.body.querySelector(".lyra-icon--rack")).toBeNull();
    });
  });
});
