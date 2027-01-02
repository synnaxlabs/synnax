// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  group,
  label,
  panel,
  type resource,
  status,
  type Synnax,
  view,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Status } from "@/feature/status";
import { createTestLabel } from "@/platform/label/testutil";
import { Modals } from "@/platform/modals";
import {
  createTabWrapper,
  createTestView,
  expectNarrowToolbar,
  findToolbarIconButton,
  openFilterProperty,
  openSortMenu,
} from "@/platform/view/testutil";
import {
  awaitTextEditing,
  commitTextEdit,
  createTestClientWithGrants,
  getBySelector,
  pickOption,
  queryIconButton,
  renderLazy,
} from "@/testutil";

const client = createTestClient();

const TAB = { variant: "view", type: Status.Explorer.TAB_TYPE } as const;

const { Content: Explorer } = Status.Explorer.TAB;

const renderSearchedStatus = async (): Promise<status.Status> => {
  const s = await client.statuses.set(
    status.create({ name: uniqueName("status"), variant: "info", message: "m" }),
  );
  const { wrapper } = await createTabWrapper({ client, tab: TAB });
  await renderLazy(
    <>
      <Explorer />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  const search = await screen.findByPlaceholderText("Search statuses...");
  fireEvent.change(search, { target: { value: s.name } });
  return s;
};

describe("status explorer", () => {
  it("should list statuses matching a search", async () => {
    const s = await renderSearchedStatus();
    expect(await screen.findByText(s.name)).toBeTruthy();
  });

  it("should show a chip for each field of a view saved by 0.61", async () => {
    const saved = await createTestLabel(client, {
      name: uniqueName("label"),
      color: { type: "fixed", value: "#F00000" },
    });
    const stored = await createTestView(client, {
      name: uniqueName("view"),
      type: "status",
      where: { labels: [saved.key], variant: { in: ["error"] } },
    });
    const { wrapper } = await createTabWrapper({
      client,
      tab: { variant: "resource", resource: view.resourceID(stored.key) },
    });
    await renderLazy(<Explorer />, { wrapper });
    expect(await screen.findByText(saved.name)).toBeTruthy();
    expect(screen.getByText("Labels")).toBeTruthy();
    expect(screen.getByText("Variants")).toBeTruthy();
    expect(screen.getByText("Error")).toBeTruthy();
  });

  it("should take a deleted status out of the selection", async () => {
    const s = await renderSearchedStatus();
    await screen.findByText(s.name);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select" }));
    await screen.findByText("1 selected");
    await client.statuses.delete(s.key);
    await waitFor(() => expect(screen.queryByText("1 selected")).toBeNull());
  });

  it("should rename a status in place from the context menu", async () => {
    const s = await renderSearchedStatus();
    fireEvent.contextMenu(await screen.findByText(s.name));
    fireEvent.click(await screen.findByText("Rename"));
    const editor = await awaitTextEditing(List.itemNameID(s.key));
    const renamed = uniqueName("renamed");
    commitTextEdit(editor, renamed);
    await waitFor(async () =>
      expect((await client.statuses.retrieve(s.key)).name).toBe(renamed),
    );
  });
});

/** Creates three statuses with their own label. Each sort lists them differently. */
const createSorted = async () => {
  const only = await createTestLabel(client, {
    name: uniqueName("label"),
    color: { type: "fixed", value: "#F00000" },
  });
  const prefix = uniqueName("sorted");
  const variants = { b: "info", c: "error", a: "info" } as const;
  const [b, c, a] = await client.statuses.set(
    Object.entries(variants).map(([name, variant], i) =>
      status.create({
        name: `${prefix}_${name}`,
        variant,
        message: "m",
        time: TimeStamp.seconds(i + 1),
        labels: [only.key],
      }),
    ),
  );
  const names = () =>
    screen.queryAllByText(new RegExp(`^${prefix}_`)).map((e) => e.textContent);
  return { a, b, c, names, only };
};

const pick = async (from: RegExp, to: string) => {
  fireEvent.click(await screen.findByRole("button", { name: from }));
  fireEvent.click(await screen.findByRole("option", { name: to }));
};

describe("status explorer sort", () => {
  /** Opens a view of the three statuses of {@link createSorted}. */
  const renderView = async (as?: Synnax) => {
    const { only, ...sorted } = await createSorted();
    const { key: viewKey } = await createTestView(client, {
      name: uniqueName("view"),
      type: "status",
      where: { labels: [only.key] },
    });
    const { wrapper } = await createTabWrapper({
      client,
      as,
      tab: { variant: "resource", resource: view.resourceID(viewKey) },
    });
    const { unmount } = await renderLazy(<Explorer />, { wrapper });
    const reopen = async () => {
      unmount();
      await renderLazy(<Explorer />, { wrapper });
    };
    return { ...sorted, viewKey, reopen };
  };

  it("should offer the four sorts, severity first", async () => {
    await renderView();
    expect(await openSortMenu("Severity")).toEqual([
      "Severity",
      "Newest first",
      "Oldest first",
      "Name",
    ]);
  });

  it("should list by severity, then by name", async () => {
    const { a, b, c, names } = await renderView();
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
  });

  it("should not move a status by severity when only its time changes", async () => {
    const { a, b, c, names } = await renderView();
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
    await client.statuses.set({ ...b, message: "beat", time: TimeStamp.seconds(10) });
    expect(await screen.findByText("beat")).toBeTruthy();
    expect(names()).toEqual([c.name, a.name, b.name]);
  });

  it("should move a status that turns into an error to the top", async () => {
    const { a, b, c, names } = await renderView();
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
    await client.statuses.set({ ...b, variant: "error" });
    await waitFor(() => expect(names()).toEqual([b.name, c.name, a.name]));
  });

  it("should move a status that takes a new time in an order by time", async () => {
    const { a, b, c, names } = await renderView();
    await pick(/Severity/, "Newest first");
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    await client.statuses.set({ ...b, time: TimeStamp.seconds(10) });
    await waitFor(() => expect(names()).toEqual([b.name, a.name, c.name]));
  });

  it("should list by each picked sort", async () => {
    const { a, b, c, names } = await renderView();
    await pick(/Severity/, "Newest first");
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    await pick(/Newest first/, "Oldest first");
    await waitFor(() => expect(names()).toEqual([b.name, c.name, a.name]));
    await pick(/Oldest first/, "Name");
    await waitFor(() => expect(names()).toEqual([a.name, b.name, c.name]));
    await pick(/Name/, "Severity");
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
  });

  it("should save the picked sort to the view", async () => {
    const { a, b, c, names, viewKey, reopen } = await renderView();
    await pick(/Severity/, "Name");
    await waitFor(async () =>
      expect(await createTestClient().views.retrieve(viewKey)).toMatchObject({
        sort: "name",
      }),
    );
    await reopen();
    await waitFor(() => expect(names()).toEqual([a.name, b.name, c.name]));
  });

  it("should show the sort read-only to a subject who cannot update views", async () => {
    const reader = await createTestClientWithGrants(client, {
      retrieve: [
        status.TYPE_RESOURCE_ID,
        view.TYPE_RESOURCE_ID,
        label.TYPE_RESOURCE_ID,
        group.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
      ],
    });
    const { a, b, c, names } = await renderView(reader);
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
    fireEvent.click(screen.getByText("Severity"));
    expect(screen.queryByText("Newest first")).toBeNull();
  });
});

describe("status explorer sort of all statuses", () => {
  it("should hide the sort while the search holds a term", async () => {
    const { wrapper } = await createTabWrapper({ client, tab: TAB });
    await renderLazy(<Explorer />, { wrapper });
    expect(await screen.findByText("Severity")).toBeTruthy();
    const search = screen.getByPlaceholderText("Search statuses...");
    fireEvent.change(search, { target: { value: "term" } });
    await waitFor(() => expect(screen.queryByText("Severity")).toBeNull());
    fireEvent.change(search, { target: { value: "" } });
    expect(await screen.findByText("Severity")).toBeTruthy();
  });

  it("should center the icons of the filter and the sort in a narrow pane", async () => {
    const { wrapper } = await createTabWrapper({ client, tab: TAB });
    await renderLazy(
      <div style={{ width: 270 }}>
        <Explorer />
      </div>,
      { wrapper },
    );
    await expectNarrowToolbar();
  });

  it("should list by the picked sort and not keep it", async () => {
    const { a, b, c, names, only } = await createSorted();
    const { wrapper } = await createTabWrapper({ client, tab: TAB });
    // The Core also holds the statuses of other specs, which can fill the drawn rows.
    const open = async () => {
      const { unmount } = await renderLazy(<Explorer />, { wrapper });
      const picker = await openFilterProperty("Labels");
      await pickOption(only.name, "Search labels...", picker);
      return unmount;
    };
    const close = await open();
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
    await pick(/Severity/, "Name");
    await waitFor(() => expect(names()).toEqual([a.name, b.name, c.name]));
    close();
    await open();
    await waitFor(() => expect(names()).toEqual([c.name, a.name, b.name]));
  });
});

describe("status explorer permissions", () => {
  const createEditor = async (creatable: resource.ID[] = []) =>
    await createTestClientWithGrants(client, {
      retrieve: [
        status.TYPE_RESOURCE_ID,
        view.TYPE_RESOURCE_ID,
        label.TYPE_RESOURCE_ID,
        group.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
      ],
      update: [view.TYPE_RESOURCE_ID],
      create: [view.TYPE_RESOURCE_ID, ...creatable],
    });

  const renderExplorer = async (as: Synnax) => {
    const { wrapper } = await createTabWrapper({ client, as, tab: TAB });
    await renderLazy(
      <>
        <Explorer />
        <Modals.Stack />
      </>,
      { wrapper },
    );
  };

  it("should withhold the create button from a subject who cannot create statuses", async () => {
    await renderExplorer(await createEditor());
    await waitFor(() =>
      expect(
        queryIconButton(getBySelector(document.body, ".console-view__views"), "add"),
      ).toBeTruthy(),
    );
    expect(
      queryIconButton(getBySelector(document.body, ".console-view__toolbar"), "add"),
    ).toBeNull();
  });

  it("should offer the create button to a subject who may create statuses", async () => {
    await renderExplorer(await createEditor([status.TYPE_RESOURCE_ID]));
    expect(await findToolbarIconButton("add")).toBeTruthy();
  });
});
