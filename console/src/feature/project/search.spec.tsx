// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Project } from "@/feature/project";
import { describePath } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

describe("project/search", () => {
  it("selects the project when the search result is selected", async () => {
    const p = await client.projects.create({
      name: uniqueName("project"),
    });
    const item = createResource(project.resourceID(p.key), p.name);
    const SearchListItem = Project.SEARCH_LIST_ITEMS.project;
    if (SearchListItem == null)
      throw new Error("project SearchListItem is not defined");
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
          <SearchListItem key={item.key} itemKey={item.key} index={0} />
        </Select.Frame>
      );
    };
    const { wrapper, store } = await createConsoleWrapper({ client });
    render(<Harness />, { wrapper });
    fireEvent.click(await screen.findByText(p.name), { detail: 0 });
    await waitFor(() =>
      expect(Session.Project.selectOptionalSelected(store.getState())).toBe(p.key),
    );
  });
});

describePath({
  type: "project",
  resourceID: project.resourceID,
  listItems: Project.SEARCH_LIST_ITEMS,
  create: async (client, args) => await client.projects.create(args),
});
