// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, resource, Synnax } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { canvas, latestSample, readout } from "@synnaxlabs/pluto/ether";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, type RenderOptions, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Modals } from "@/platform/modals";
import type { ListItem, ListItems, PartProps } from "@/platform/search/ListItem";
import { Tree } from "@/platform/tree";
import { createResource } from "@/platform/tree/testutil";
import {
  createConsoleWrapper,
  renderSuspended,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
} from "@/testutil";

export interface RenderPanesParams extends Pick<RenderOptions, "onCaughtError"> {
  client: Synnax;
  listItem: ListItem | undefined;
  items: resource.Resource[];
}

export interface RenderedPanes {
  store: TestStore;
  /** Highlights the item at an index: its pane mounts in place of the last one. */
  highlight: (index: number) => void;
}

/**
 * Renders the pane of the first item in a list of items, as the search list does for
 * the highlighted result. A pane that colors code or draws needs a browser spec.
 */
export const renderPanes = async ({
  client,
  listItem,
  items,
  onCaughtError,
}: RenderPanesParams): Promise<RenderedPanes> => {
  if (listItem == null) throw new Error(`${items[0].id.type} has no list item`);
  const { Pane } = listItem;
  const Harness = ({ item }: PartProps): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({ data: items });
    return (
      <Select.Frame<string, resource.Resource>
        {...staticProps}
        value={undefined}
        onChange={() => {}}
      >
        <Pane key={item.key} item={item} />
      </Select.Frame>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({
    client,
    additionalRegistry: {
      ...canvas.REGISTRY,
      ...latestSample.REGISTRY,
      ...readout.REGISTRY,
    },
    telemetry: true,
  });
  // The window draws the modals that a pane's actions open, under the tree provider of
  // the Console.
  const createPanes = (index: number): ReactElement => (
    <Tree.Provider items={{}}>
      <Harness item={items[index]} />
      <Modals.Stack />
    </Tree.Provider>
  );
  const { rerender } = await renderSuspended(createPanes(0), {
    wrapper,
    onCaughtError,
  });
  return { store, highlight: (index) => rerender(createPanes(index)) };
};

export interface RenderPaneParams extends Omit<RenderPanesParams, "items"> {
  item: resource.Resource;
}

/** Renders the pane of one item, as {@link renderPanes} does. */
export const renderPane = async ({
  item,
  ...rest
}: RenderPaneParams): Promise<TestStore> =>
  (await renderPanes({ ...rest, items: [item] })).store;

export interface RenderRowsParams {
  client: Synnax;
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
      const store = await renderRows({
        client,
        listItem: listItems[type],
        items: [createResource(resourceID(key), name)],
      });
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText(name), { detail: 0 });
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.key).toBe(key);
    });
  });
};

export interface DescribePathParams {
  type: resource.Type;
  resourceID: (key: string) => resource.ID;
  listItems: ListItems;
  /** The project is for a type whose records must be in one. */
  create: (
    client: Synnax,
    args: { name: string; handle: string },
    project: project.Key,
  ) => Promise<{ key: string }>;
}

/** Tests that the pane of a result shows the path of its record under the name. */
export const describePath = ({
  type,
  resourceID,
  listItems,
  create,
}: DescribePathParams): void => {
  const client = createTestClient();
  describe(`${type}/search path`, () => {
    it("should show the path of a record at the top", async () => {
      const name = uniqueName(type);
      const handle = `h_${uuid.create().replaceAll("-", "_")}`;
      const { key } = await create(
        client,
        { name, handle },
        await createPanelProject(client),
      );
      await renderPane({
        client,
        listItem: listItems[type],
        item: createResource(resourceID(key), name),
      });
      expect(await screen.findByRole("button", { name: handle })).toBeTruthy();
    });
  });
};
