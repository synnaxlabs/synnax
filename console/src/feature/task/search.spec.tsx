// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen } from "@testing-library/react";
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
});
