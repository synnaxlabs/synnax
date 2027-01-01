// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, ranger, type resource, type Synnax } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { TimeRange, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Range } from "@/feature/range";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { focusResource } from "@/platform/panel/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { renderPane } from "@/platform/search/testutil";
import { createResource, renderResourceMenu } from "@/platform/tree/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  resolveFocusedTab,
  selectRange,
  selectTestProject,
} from "@/testutil";

const client = createTestClient();

const createHarness = (
  item: resource.Resource,
  onStatuses: (statuses: Status.NotificationSpec[]) => void = () => {},
) => {
  const SearchListItem = Range.SEARCH_LIST_ITEMS.range;
  if (SearchListItem == null) throw new Error("range SearchListItem is not defined");
  const Harness = (): ReactElement => {
    onStatuses(Status.useNotifications().statuses);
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
  return Harness;
};

/**
 * Renders the search item of a new range with a clock that stays at the start of the
 * range, so the start formats as "Today ...", also when midnight passes.
 */
const renderToday = async () => {
  const start = TimeStamp.now();
  const rng = await createTestRange(client, {
    timeRange: new TimeRange(start, start.add(TimeSpan.HOUR)),
  });
  const Harness = createHarness(createResource(ranger.resourceID(rng.key), rng.name));
  const { wrapper, store } = await createConsoleWrapper({ client });
  await selectTestProject(store, client);
  const clock = () => start;
  const { container } = render(
    <ClockProvider value={clock}>
      <Harness />
    </ClockProvider>,
    { wrapper },
  );
  return { rng, container, store };
};

describe("range/search", () => {
  describe("SearchListItem", () => {
    it("renders the resource name and time range", async () => {
      const { rng, container } = await renderToday();
      expect(await screen.findByText(rng.name)).toBeTruthy();
      await waitFor(() => expect(container.textContent).toContain("Today"));
    });

    it("opens the range without adding it to the favorites", async () => {
      const { rng, container, store } = await renderToday();
      await waitFor(() => expect(container.textContent).toContain("Today"));
      fireEvent.click(await screen.findByText(rng.name), { detail: 0 });
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource).toEqual(ranger.resourceID(rng.key));
      expect(selectRange(store.getState(), rng.key)).toBeUndefined();
    });

    it("opens the range when selected before it loads", async () => {
      const rng = await createTestRange(client);
      // A client opened after the create does not hold the range, so it loads late.
      const fresh = createTestClient();
      const item = createResource(ranger.resourceID(rng.key), rng.name);
      const Harness = createHarness(item);
      const { wrapper, store } = await createConsoleWrapper({ client: fresh });
      await selectTestProject(store, fresh);
      render(<Harness />, { wrapper });
      fireEvent.click(await screen.findByText(rng.name), { detail: 0 });
      const tab = await resolveFocusedTab(store, fresh);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource).toEqual(ranger.resourceID(rng.key));
    });

    it("reports an error when the selected range does not exist", async () => {
      const item = createResource(ranger.resourceID(uuid.create()), "missing");
      let statuses: Status.NotificationSpec[] = [];
      const Harness = createHarness(item, (s) => (statuses = s));
      const { wrapper } = await createConsoleWrapper({ client });
      render(<Harness />, { wrapper });
      fireEvent.click(await screen.findByText("missing"), { detail: 0 });
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            variant: "error",
            name: "missing",
            message: "Failed to select range",
          }),
        ),
      );
    });
  });

  describe("Pane", () => {
    const renderRangePane = async (rng: ranger.Range, as: Synnax = client) =>
      await renderPane({
        client: as,
        listItem: Range.SEARCH_LIST_ITEMS.range,
        item: createResource(ranger.resourceID(rng.key), rng.name),
      });

    it("should plot the range on a new line plot", async () => {
      const rng = await createTestRange(client);
      const store = await renderRangePane(rng);
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Plot"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe(lineplot.TYPE_RESOURCE_ID.type);
      await waitFor(async () =>
        expect((await client.linePlots.retrieve(tab.resource.key)).ranges).toEqual([
          expect.objectContaining({ variant: "key", key: rng.key }),
        ]),
      );
    });

    it("should add the range to the focused line plot", async () => {
      const rng = await createTestRange(client);
      const plot = await client.linePlots.create({
        project: await createPanelProject(client),
        name: uniqueName("plot"),
      });
      const store = await renderRangePane(rng);
      await act(async () => {
        await focusResource(client, store, lineplot.resourceID(plot.key), plot.project);
      });
      fireEvent.click(await screen.findByText("Add to plot"));
      await waitFor(async () =>
        expect((await client.linePlots.retrieve(plot.key)).ranges).toContainEqual(
          expect.objectContaining({ variant: "key", key: rng.key }),
        ),
      );
    });

    it("should not plot the range without the grant to create a line plot", async () => {
      const rng = await createTestRange(client);
      const restricted = await createTestClientWithGrants(client, {
        retrieve: [ranger.TYPE_RESOURCE_ID],
        update: [ranger.TYPE_RESOURCE_ID],
      });
      await renderRangePane(rng, restricted);
      // Rename is in the same list of actions, gated on a grant of the same load.
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Plot")).toBeNull();
    });
  });
});

describe("range/search menu", () => {
  const renderMenu = async (): Promise<void> => {
    const rng = await createTestRange(client);
    const Item = Range.SEARCH_LIST_ITEMS.range;
    assertDefined(Item);
    await renderResourceMenu(
      <Item.ContextMenu item={createResource(ranger.resourceID(rng.key), rng.name)} />,
      { client },
    );
    await screen.findByText("Labels");
  };

  it("should offer the upload to Sift, as the other range menus do", async () => {
    await createSiftEnvironment(client);
    await renderMenu();
    expect(await screen.findByText("Upload to Sift")).toBeTruthy();
  });

  it("should offer the rename of the palette once", async () => {
    await renderMenu();
    expect(screen.getAllByText("Rename")).toHaveLength(1);
  });
});
