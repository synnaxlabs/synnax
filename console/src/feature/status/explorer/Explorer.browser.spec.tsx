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
  type Synnax as Client,
  view,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Status } from "@/feature/status";
import { createTestLabel } from "@/platform/label/testutil";
import { Modals } from "@/platform/modals";
import { createTabWrapper, findToolbarIconButton } from "@/platform/view/testutil";
import {
  awaitTextEditing,
  commitTextEdit,
  createTestClientWithGrants,
  getBySelector,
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
    const stored = await client.views.create({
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

describe("status explorer sort", () => {
  /** Opens a view of three statuses, whose names are not in order of time. */
  const renderView = async (as?: Client) => {
    const { key: labelKey } = await createTestLabel(client, {
      name: uniqueName("label"),
      color: { type: "fixed", value: "#F00000" },
    });
    const prefix = uniqueName("sorted");
    const [b, c, a] = await client.statuses.set(
      ["b", "c", "a"].map((name, i) =>
        status.create({
          name: `${prefix}_${name}`,
          variant: "info",
          message: "m",
          time: TimeStamp.seconds(i + 1),
          labels: [labelKey],
        }),
      ),
    );
    const { key: viewKey } = await client.views.create({
      name: uniqueName("view"),
      type: "status",
      where: { labels: [labelKey] },
    });
    const { wrapper } = await createTabWrapper({
      client,
      as,
      tab: { variant: "resource", resource: view.resourceID(viewKey) },
    });
    await renderLazy(<Explorer />, { wrapper });
    const names = () =>
      screen.queryAllByText(new RegExp(`^${prefix}_`)).map((e) => e.textContent);
    return { a, b, c, names, viewKey };
  };

  const pick = async (from: RegExp, to: string) => {
    fireEvent.click(await screen.findByRole("button", { name: from }));
    fireEvent.click(await screen.findByText(to));
  };

  it("should list newest first, and move a status that takes a new time", async () => {
    const { a, b, c, names } = await renderView();
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    await client.statuses.set({ ...b, time: TimeStamp.seconds(10) });
    await waitFor(() => expect(names()).toEqual([b.name, a.name, c.name]));
  });

  it("should list by the picked sort and save it to the view", async () => {
    const { a, b, c, names, viewKey } = await renderView();
    await pick(/Newest first/, "Oldest first");
    await waitFor(() => expect(names()).toEqual([b.name, c.name, a.name]));
    await pick(/Oldest first/, "Name");
    await waitFor(() => expect(names()).toEqual([a.name, b.name, c.name]));
    await waitFor(async () =>
      expect(await createTestClient().views.retrieve(viewKey)).toMatchObject({
        sort: "name",
      }),
    );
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
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    fireEvent.click(screen.getByText("Newest first"));
    expect(screen.queryByText("Oldest first")).toBeNull();
  });
});

describe("status explorer sort of all statuses", () => {
  /** Opens the static view on three statuses, whose names are not in order of time. */
  const renderAll = async () => {
    // The first character and the later times keep the three at the top of the list,
    // which also holds the statuses of other specs.
    const prefix = `!${uniqueName("all")}`;
    const start = TimeStamp.now().add(TimeSpan.days(1));
    const [b, c, a] = await client.statuses.set(
      ["b", "c", "a"].map((name, i) =>
        status.create({
          name: `${prefix}_${name}`,
          variant: "info",
          message: "m",
          time: start.add(TimeSpan.seconds(i)),
        }),
      ),
    );
    onTestFinished(async () => {
      await createTestClient().statuses.delete([a.key, b.key, c.key]);
    });
    const { wrapper } = await createTabWrapper({ client, tab: TAB });
    const open = async () => await renderLazy(<Explorer />, { wrapper });
    const { unmount } = await open();
    const reopen = async () => {
      unmount();
      await open();
    };
    const names = () =>
      screen.queryAllByText(new RegExp(`^${prefix}_`)).map((e) => e.textContent);
    return { a, b, c, names, reopen };
  };

  it("should hide the sort while the search holds a term", async () => {
    const { a, names } = await renderAll();
    expect(await screen.findByText("Newest first")).toBeTruthy();
    const search = screen.getByPlaceholderText("Search statuses...");
    fireEvent.change(search, { target: { value: a.name } });
    await waitFor(() => expect(screen.queryByText("Newest first")).toBeNull());
    fireEvent.change(search, { target: { value: "" } });
    expect(await screen.findByText("Newest first")).toBeTruthy();
    await waitFor(() => expect(names()).toHaveLength(3));
  });

  it("should list by the picked sort and not keep it", async () => {
    const { a, b, c, names, reopen } = await renderAll();
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    fireEvent.click(await screen.findByRole("button", { name: /Newest first/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Name" }));
    await waitFor(() => expect(names()).toEqual([a.name, b.name, c.name]));
    await reopen();
    await waitFor(() => expect(names()).toEqual([a.name, c.name, b.name]));
    expect(screen.getByText("Newest first")).toBeTruthy();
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

  const renderExplorer = async (as: Client) => {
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
