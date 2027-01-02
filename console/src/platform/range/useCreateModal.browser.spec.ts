// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  holdRequests,
  rejectRequests,
} from "@synnaxlabs/client/testutil";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { createTestLabel } from "@/platform/label/testutil";
import {
  findButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { Range } from "@/platform/range";
import {
  createOffPageTestRange,
  createTestRange,
  createTestRangeName,
} from "@/platform/range/testutil";
import { Session } from "@/session";

const client = createTestClient();

interface OpenModalOptions {
  client?: Synnax | null;
  analytics?: Analytics.Sink;
}

const openModal = async (
  params?: Range.CreateModalParams,
  { client: c = null, analytics }: OpenModalOptions = {},
): Promise<ModalOpenerHandle<Promise<ranger.Key | null>>> => {
  const handle = await renderModalOpener(Range.useCreateModal, [params ?? {}], {
    client: c,
    analytics,
  });
  await waitFor(() => expect(findButton("Create")).toBeTruthy());
  return handle;
};

const isOpen = (): boolean => screen.queryAllByText("Create").length > 0;

const clickWhenEnabled = async (text: string): Promise<void> => {
  await waitFor(() => {
    const button = findButton(text);
    expect(button.className).not.toContain("disabled");
    fireEvent.click(button);
  });
};

describe("Range.useCreateModal", () => {
  it("should disable Create when there is no connected client", async () => {
    await openModal();
    expect(findButton("Create").className).toContain("lyra--disabled");
  });

  it("should prefill the form from the initial params", async () => {
    await openModal({
      name: "Prefilled Range",
      timeRange: { start: "1000", end: "2000" },
    });
    expect(screen.getByDisplayValue("Prefilled Range")).toBeTruthy();
  });

  it("should show an error at the name field on a Create with a blank name", async () => {
    const { result } = await openModal(
      { timeRange: { start: "1000", end: "2000" } },
      { client },
    );
    const input = screen.getByPlaceholderText("Range name");
    fireEvent.change(input, { target: { value: "   " } });
    await clickWhenEnabled("Create");
    expect(await screen.findByText("Name is required")).toBeTruthy();
    const name = createTestRangeName(client, "named");
    fireEvent.change(input, { target: { value: name } });
    await clickWhenEnabled("Create");
    const key = await result();
    expect((await client.ranges.retrieve(name)).key).toEqual(key);
  });

  it("should create the range on the Core without adding it to the favorites", async () => {
    const name = createTestRangeName(client, "persisted");
    const { store } = await openModal(
      { name, timeRange: { start: "1", end: "2" } },
      { client },
    );
    await clickWhenEnabled("Create");
    await waitFor(() => expect(isOpen()).toBe(false));
    await waitFor(async () => {
      const retrieved = await client.ranges.retrieve(name);
      expect(retrieved.name).toEqual(name);
      expect(retrieved.color).toBeUndefined();
    });
    expect(store.getState()[Session.Range.SLICE_NAME].ranges).toEqual([]);
  });

  it("should link the range to the named color picked from its swatch", async () => {
    const palette = await client.groups.create({
      scope: "color",
      name: uniqueName("palette"),
    });
    const named = await client.colors.create({
      name: uniqueName("color"),
      light: "#00ff00",
      group: palette.key,
    });
    const name = createTestRangeName(client, "colored");
    await openModal({ name, timeRange: { start: "1", end: "2" } }, { client });
    fireEvent.click(screen.getByRole("button", { name: "Color" }));
    const swatch = await screen.findByRole("button", { name: named.name });
    fireEvent.click(swatch);
    fireEvent.keyDown(swatch, { key: "Escape", code: "Escape" });
    await clickWhenEnabled("Create");
    await waitFor(async () => {
      const { color: stored } = await client.ranges.retrieve(name);
      expect(stored).toEqual({ type: "named", key: named.key });
    });
  });

  it("should create the range with every nanosecond of its time range", async () => {
    const name = createTestRangeName(client, "exact");
    // A float64 cannot hold these bounds to the nanosecond.
    const timeRange = TimeStamp.now()
      .add(TimeSpan.nanoseconds(1))
      .spanRange(TimeSpan.minutes(5));
    await openModal({ name, timeRange: timeRange.string }, { client });
    await clickWhenEnabled("Create");
    await waitFor(async () =>
      expect((await client.ranges.retrieve(name)).timeRange).toEqual(timeRange),
    );
  });

  it("should resolve with the key of the range it creates", async () => {
    const name = createTestRangeName(client, "prompted");
    const { result } = await openModal(
      { name, timeRange: { start: "1", end: "2" } },
      { client },
    );
    await clickWhenEnabled("Create");
    const key = await result();
    expect(key).toEqual((await client.ranges.retrieve(name)).key);
  });

  it("should report the range it saved to the Core", async () => {
    const analytics = createTestSink();
    await openModal(
      {
        name: createTestRangeName(client, "reported"),
        timeRange: { start: "1", end: "2" },
      },
      { client, analytics },
    );
    await clickWhenEnabled("Create");
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("range_created", {}),
    );
  });

  it("should close on save after the prefilled parent is cleared", async () => {
    const parent = await createOffPageTestRange(client);
    const name = createTestRangeName(client, "orphaned");
    await openModal(
      {
        name,
        timeRange: { start: "1000", end: "2000" },
        parent: parent.key,
      },
      { client },
    );
    fireEvent.click(await screen.findByLabelText(`Clear ${parent.name}`));
    await waitFor(() => expect(screen.getByText("Parent range")).toBeTruthy());
    await clickWhenEnabled("Create");
    await waitFor(() => expect(isOpen()).toBe(false));
    const created = await client.ranges.retrieve(name);
    expect(await client.ranges.retrieveParent(created.key)).toBeNull();
  });

  it("should attach the parent and labels", async () => {
    const parent = await createTestRange(client);
    const label = await createTestLabel(client, {
      name: uniqueName("label"),
      color: { type: "fixed", value: "#E774D0" },
    });
    const childName = uniqueName("child");
    await openModal(
      {
        name: childName,
        timeRange: { start: "1", end: "2" },
        parent: parent.key,
        labels: [label.key],
      },
      { client },
    );
    await clickWhenEnabled("Create");
    let childKey = "";
    await waitFor(async () => {
      childKey = (await client.ranges.retrieve(childName)).key;
    });
    await waitFor(async () => {
      const retrievedParent = await client.ranges.retrieveParent(childKey);
      expect(retrievedParent?.key).toEqual(parent.key);
    });
    await waitFor(async () => {
      const created = await client.ranges.retrieve(childName);
      const labels = await created.retrieveLabels();
      expect(labels.map((l) => l.key)).toContain(label.key);
    });
  });
});

describe("Range.useCreateChildModal", () => {
  /** Opens the dialog for a child of the parent and enters a name, which it returns. */
  const openChild = async (parent: ranger.Range, as: Synnax = client) => {
    const name = createTestRangeName(client, "child");
    await renderModalOpener(Range.useCreateChildModal, [parent], { client: as });
    fireEvent.change(await screen.findByLabelText("Range name"), {
      target: { value: name },
    });
    return name;
  };

  /** Creates the child in the open dialog, and returns its time. */
  const create = async (name: string, parent: ranger.Range): Promise<TimeRange> => {
    await clickWhenEnabled("Create");
    const child = await waitFor(async () => await client.ranges.retrieve(name));
    expect(child.parent).toEqual(parent.key);
    return child.timeRange;
  };

  /** Creates a child of a range with the time, and returns the time of the child. */
  const childTimeOf = async (timeRange: TimeRange): Promise<TimeRange> => {
    const parent = await createTestRange(client, { timeRange });
    return await create(await openChild(parent), parent);
  };

  // 1 to 3 PM local time, on a day that is over.
  const ONE = new TimeStamp(new Date(2026, 2, 2, 13));
  const TWO = ONE.add(TimeSpan.HOUR);
  const THREE = TWO.add(TimeSpan.HOUR);
  const AFTERNOON = new TimeRange(ONE, THREE);

  /** Creates a range from 1 to 3 PM with a child for each time. */
  const createParent = async (...children: TimeRange[]): Promise<ranger.Range> => {
    const parent = await createTestRange(client, { timeRange: AFTERNOON });
    for (const timeRange of children)
      await createTestRange(client, { timeRange, parent: parent.key });
    return parent;
  };

  const isChildrenRead = (target: string, req: unknown): boolean =>
    target === "/range/retrieve" &&
    ranger.retrieveRequestZ.parse(req).where?.parents != null;

  /** The read that the dialog makes of the children, as the lists of a range do. */
  const childrenOf = (parent: ranger.Range): ranger.RetrieveMultipleParams => ({
    where: { parents: [parent.key] },
    order: { field: "time_range_start", descending: false },
  });

  const findTime = async (bound: "Start" | "End", hour: number): Promise<HTMLElement> =>
    await screen.findByRole("button", {
      name: new RegExp(`^${bound}, .*${hour}:00$`),
    });

  it("should start the child after the last child of a completed range", async () => {
    const parent = await createParent(new TimeRange(ONE, TWO));
    const name = await openChild(parent);
    await findTime("Start", 14);
    expect(await create(name, parent)).toEqual(new TimeRange(TWO, THREE));
  });

  it("should give the child the longest gap when a child reaches the end", async () => {
    const parent = await createParent(new TimeRange(TWO, THREE));
    const name = await openChild(parent);
    await findTime("End", 14);
    expect(await create(name, parent)).toEqual(new TimeRange(ONE, TWO));
  });

  it("should open with the free time when the cache holds the children", async () => {
    const parent = await createParent(new TimeRange(ONE, TWO));
    const reader = createTestClient();
    await reader.ranges.watch(childrenOf(parent)).retrieve();
    // The dialog can read the children again to confirm them. The Core never gets that
    // read, so the time comes from the cache.
    holdRequests(reader, isChildrenRead);
    await openChild(parent, reader);
    await findTime("Start", 14);
  });

  it("should show the time of the parent until the children load", async () => {
    const parent = await createParent(new TimeRange(ONE, TWO));
    const reader = createTestClient();
    const { release, sent } = holdRequests(reader, isChildrenRead);
    const name = await openChild(parent, reader);
    await expect.poll(sent).toBe(1);
    await findTime("Start", 13);
    release();
    await findTime("Start", 14);
    expect(await create(name, parent)).toEqual(new TimeRange(TWO, THREE));
  });

  const EDITS: [does: string, edit: (parent: ranger.Range) => Promise<void>][] = [
    [
      "changes the time",
      async () => {
        fireEvent.click(await screen.findByRole("button", { name: "Completed" }));
        fireEvent.click(await screen.findByRole("menuitem", { name: "Reopen" }));
      },
    ],
    [
      "goes to the time",
      async () => {
        fireEvent.focus(await findTime("Start", 13));
      },
    ],
    [
      "clears the parent",
      async ({ name }) => {
        fireEvent.click(await screen.findByLabelText(`Clear ${name}`));
      },
    ],
  ];
  it.each(EDITS)(
    "should keep the time when the user %s before the children load",
    async (_, edit) => {
      const parent = await createParent(new TimeRange(ONE, TWO));
      const reader = createTestClient();
      const { release, sent } = holdRequests(reader, isChildrenRead);
      const name = await openChild(parent, reader);
      await expect.poll(sent).toBe(1);
      await edit(parent);
      release();
      const children = reader.ranges.watch(childrenOf(parent));
      await waitFor(() => expect(children.getCached()?.records).toHaveLength(1));
      await clickWhenEnabled("Create");
      const child = await waitFor(async () => await client.ranges.retrieve(name));
      expect(child.timeRange.start).toEqual(ONE);
    },
  );

  it("should keep the time of the parent when the children do not load", async () => {
    const parent = await createParent(new TimeRange(ONE, TWO));
    const reader = createTestClient();
    const spy = rejectRequests(reader, isChildrenRead, new Error("Core unreachable"));
    const name = await openChild(parent, reader);
    await waitFor(() => expect(spy).toHaveBeenCalled());
    expect(await create(name, parent)).toEqual(AFTERNOON);
    expect(screen.queryByText("Core unreachable")).toBeNull();
  });

  it("should give the child of a completed range the time of its parent", async () => {
    const end = TimeStamp.now().sub(TimeSpan.minutes(15));
    const parent = new TimeRange(end.sub(TimeSpan.HOUR), end);
    expect(await childTimeOf(parent)).toEqual(parent);
  });

  it("should start the child of an open range now and leave it open", async () => {
    const before = TimeStamp.now();
    const child = await childTimeOf(
      new TimeRange(before.sub(TimeSpan.HOUR), TimeStamp.MAX),
    );
    expect(child.start.afterEq(before)).toBe(true);
    expect(child.start.beforeEq(TimeStamp.now())).toBe(true);
    expect(child.end).toEqual(TimeStamp.MAX);
  });

  it("should end the child of a running range at the planned end of its parent", async () => {
    const before = TimeStamp.now();
    const end = before.add(TimeSpan.days(1));
    const child = await childTimeOf(new TimeRange(before.sub(TimeSpan.HOUR), end));
    expect(child.start.afterEq(before)).toBe(true);
    expect(child.end).toEqual(end);
  });

  it("should plan the child of a planned range for the time of its parent", async () => {
    const start = TimeStamp.now().add(TimeSpan.days(1));
    const parent = new TimeRange(start, start.add(TimeSpan.HOUR));
    expect(await childTimeOf(parent)).toEqual(parent);
  });

  it("should leave the child of an unscheduled range unscheduled", async () => {
    const parent = new TimeRange(TimeStamp.MAX, TimeStamp.MAX);
    expect(await childTimeOf(parent)).toEqual(parent);
  });
});
