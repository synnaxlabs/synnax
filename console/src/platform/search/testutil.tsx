// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Code } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, type RenderOptions, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import type { ListItem, ListItems } from "@/platform/search/ListItem";
import { createResource } from "@/platform/tree/testutil";
import {
  createConsoleWrapper,
  renderSuspended,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
} from "@/testutil";

export interface RenderPaneParams extends Pick<RenderOptions, "onCaughtError"> {
  client: Client;
  listItem: ListItem | undefined;
  item: resource.Resource;
}

/**
 * Renders the pane of a result in a list that holds only that result, as the search
 * list does for the highlighted result. A pane that colors code needs a browser spec.
 */
export const renderPane = async ({
  client,
  listItem,
  item,
  onCaughtError,
}: RenderPaneParams): Promise<TestStore> => {
  if (listItem == null) throw new Error(`${item.id.type} has no list item`);
  const { Pane } = listItem;
  const Harness = (): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({ data: [item] });
    return (
      <Select.Frame<string, resource.Resource>
        {...staticProps}
        value={undefined}
        onChange={() => {}}
      >
        <Code.Provider>
          <Pane item={item} />
        </Code.Provider>
      </Select.Frame>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({ client });
  await renderSuspended(<Harness />, { wrapper, onCaughtError });
  return store;
};

export interface RenderRowsParams {
  client: Client;
  listItem: ListItem | undefined;
  items: resource.Resource[];
  /** The width of the list in pixels. The list fills its container when unset. */
  width?: number;
}

/** Renders the rows of items, in order, as the search list does. */
export const renderRows = async ({
  client,
  listItem: SearchListItem,
  items,
  width,
}: RenderRowsParams): Promise<TestStore> => {
  if (SearchListItem == null) throw new Error("the rows have no list item");
  const Harness = (): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({ data: items });
    return (
      <div style={{ width }}>
        <Select.Frame<string, resource.Resource>
          {...staticProps}
          value={undefined}
          onChange={() => {}}
        >
          {items.map((item, i) => (
            <SearchListItem key={item.key} itemKey={item.key} index={i} />
          ))}
        </Select.Frame>
      </div>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({ client });
  render(<Harness />, { wrapper });
  return store;
};

export interface DescribeOpenTabParams {
  /** The resource type, which also keys the list item and names the test. */
  type: resource.Type;
  /** The noun the test title uses for the resource. */
  noun: string;
  resourceID: (key: string) => resource.ID;
  listItems: ListItems;
}

/** Tests that selecting a search result opens the resource as a tab. */
export const describeOpenTab = ({
  type,
  noun,
  resourceID,
  listItems,
}: DescribeOpenTabParams): void => {
  const client = createTestClient();
  describe(`${type}/search`, () => {
    it(`opens the ${noun} as a tab when the search result is selected`, async () => {
      const key = uuid.create();
      const name = uniqueName(noun);
      const item = createResource(resourceID(key), name);
      const SearchListItem = listItems[type];
      if (SearchListItem == null)
        throw new Error(`${type} SearchListItem is not defined`);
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
      await selectTestProject(store, client);
      render(<Harness />, { wrapper });
      fireEvent.click(await screen.findByText(name), { detail: 0 });
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.key).toBe(key);
    });
  });
};
