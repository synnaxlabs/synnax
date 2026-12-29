// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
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
  await waitFor(() => expect(findButton(text).className).not.toContain("disabled"));
  fireEvent.click(findButton(text));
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
      { name: "   ", timeRange: { start: "1000", end: "2000" } },
      { client },
    );
    await clickWhenEnabled("Create");
    expect(await screen.findByText("Name is required")).toBeTruthy();
    const name = createTestRangeName(client, "named");
    fireEvent.change(screen.getByPlaceholderText("Range name"), {
      target: { value: name },
    });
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
