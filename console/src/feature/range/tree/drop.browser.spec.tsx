// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label, Synnax, view } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Select } from "@synnaxlabs/lyra/select";
import { Flux } from "@synnaxlabs/pluto";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type ReactElement, useEffect } from "react";
import { describe, expect, it } from "vitest";

import { Tree } from "@/feature/range/tree";
import { createTestLabel } from "@/platform/label/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { createConsoleWrapper, HaulProvider, renderSuspended } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const noop = () => {};

interface HarnessProps {
  label: label.Key;
  layout: view.RangeLayout;
}

/** The ranges with the label as roots, in name order. */
const Harness = ({ label, layout }: HarnessProps): ReactElement => {
  const list = Flux.useList((c) => c.ranges, {
    name: "ranges",
    query: { where: { labels: [label] }, order: { field: "name", descending: false } },
  });
  useEffect(() => list.more(), []);
  const [expanded, toggle] = Tree.useExpanded();
  const tree = Tree.use({ roots: list.data, expanded });
  return (
    <Select.Frame
      multiple
      data={tree.nodes.map((n) => n.key)}
      getItem={list.getItem}
      subscribe={list.subscribe}
      value={[]}
      onChange={noop}
    >
      <Tree.DropProvider>
        <Tree.Layout
          layout={layout}
          nodes={tree.nodes}
          expanded={expanded}
          onExpand={toggle}
          more={tree.more}
          footer={<Tree.RootDrop />}
        />
      </Tree.DropProvider>
    </Select.Frame>
  );
};

const renderTree = async (
  label: label.Key,
  names: string[],
  layout: view.RangeLayout = "tree",
  as: Synnax = client,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: as });
  await renderSuspended(
    <HaulProvider>
      <Harness label={label} layout={layout} />
    </HaulProvider>,
    { wrapper },
  );
  for (const name of names) await screen.findByRole("listitem", { name });
};

const row = (name: string): HTMLElement => screen.getByRole("listitem", { name });

const drag = (name: string): void => {
  fireEvent.dragStart(row(name), { dataTransfer: new DataTransfer() });
};

const createLabel = async (): Promise<label.Key> =>
  (
    await createTestLabel(client, {
      name: "drop",
      color: { type: "fixed", value: "#000000" },
    })
  ).key;

describe("range tree drop", () => {
  it.each<view.RangeLayout>(["tree", "list", "timeline"])(
    "should make the dropped range a child of the target in the %s layout",
    async (layout) => {
      const label = await createLabel();
      const a = await createTestRange(client, { name: "a", labels: [label] });
      const b = await createTestRange(client, { name: "b", labels: [label] });
      await renderTree(label, ["a", "b"], layout);
      drag("a");
      await waitFor(() => expect(row("b").hasAttribute("data-droppable")).toBe(true));
      expect(row("a").hasAttribute("data-droppable")).toBe(false);
      fireEvent.dragEnter(row("b"));
      expect(row("b").hasAttribute("data-drag-over")).toBe(true);
      fireEvent.drop(row("b"), { dataTransfer: new DataTransfer() });
      await waitFor(async () =>
        expect((await client.ranges.retrieve(a.key)).parent).toBe(b.key),
      );
    },
  );

  it("should refuse a drop on a range nested in the dragged range", async () => {
    const label = await createLabel();
    const a = await createTestRange(client, { name: "a", labels: [label] });
    await createTestRange(client, { name: "b", labels: [label] });
    const c = await createTestRange(client, {
      name: "c",
      labels: [label],
      parent: a.key,
    });
    await renderTree(label, ["a", "b", "c"]);
    drag("a");
    await waitFor(() => expect(row("b").hasAttribute("data-droppable")).toBe(true));
    expect(row("c").hasAttribute("data-droppable")).toBe(false);
    fireEvent.dragEnter(row("c"));
    expect(row("c").hasAttribute("data-drag-over")).toBe(false);
    fireEvent.drop(row("c"), { dataTransfer: new DataTransfer() });
    fireEvent.dragEnd(row("a"), { dataTransfer: new DataTransfer() });
    expect((await client.ranges.retrieve(a.key)).parent).not.toBe(c.key);
    expect((await client.ranges.retrieve(c.key)).parent).toBe(a.key);
  });

  it("should refuse a drop on the parent of the dragged range", async () => {
    const label = await createLabel();
    const a = await createTestRange(client, { name: "a", labels: [label] });
    await createTestRange(client, { name: "b", labels: [label] });
    await createTestRange(client, { name: "c", labels: [label], parent: a.key });
    await renderTree(label, ["a", "b", "c"]);
    drag("c");
    await waitFor(() => expect(row("b").hasAttribute("data-droppable")).toBe(true));
    expect(row("a").hasAttribute("data-droppable")).toBe(false);
  });

  it("should move a range dropped below the last row to the top level", async () => {
    const label = await createLabel();
    const a = await createTestRange(client, { name: "a", labels: [label] });
    const c = await createTestRange(client, {
      name: "c",
      labels: [label],
      parent: a.key,
    });
    await renderTree(label, ["a", "c"]);
    drag("c");
    const top = screen.getByRole("group", { name: "Top level" });
    await waitFor(() => expect(top.hasAttribute("data-droppable")).toBe(true));
    fireEvent.drop(top, { dataTransfer: new DataTransfer() });
    await waitFor(async () =>
      expect((await client.ranges.retrieve(c.key)).parent).toBeUndefined(),
    );
  });

  it("should refuse a top-level range below the last row", async () => {
    const label = await createLabel();
    await createTestRange(client, { name: "a", labels: [label] });
    await createTestRange(client, { name: "b", labels: [label] });
    await renderTree(label, ["a", "b"]);
    drag("a");
    await waitFor(() => expect(row("b").hasAttribute("data-droppable")).toBe(true));
    const top = screen.getByRole("group", { name: "Top level" });
    expect(top.hasAttribute("data-droppable")).toBe(false);
  });

  it("should haul a color, not the range, from the swatch of a range", async () => {
    const label = await createLabel();
    await createTestRange(client, { name: "a", labels: [label] });
    await renderTree(label, ["a"]);
    const swatch = within(row("a")).getByLabelText("Color");
    fireEvent.dragStart(swatch, { dataTransfer: new DataTransfer() });
    expect(swatch.hasAttribute("data-haul-source")).toBe(true);
    expect(row("a").hasAttribute("data-haul-source")).toBe(false);
  });

  it("should refuse a range the user cannot update", async () => {
    const label = await createLabel();
    const a = await createTestRange(client, { name: "a", labels: [label] });
    await createTestRange(client, { name: "b", labels: [label] });
    const viewer = await roles.get("Viewer");
    await renderTree(label, ["a", "b"], "tree", viewer);
    await waitFor(() => expect(row("a").getAttribute("draggable")).toBe("false"));
    drag("a");
    // Once the ranges related to a load, only the access check keeps b from the drop.
    const related = {
      where: { or: [{ ancestors: [a.key] }, { key: { in: [a.key] } }] },
    };
    await waitFor(() => expect(viewer.ranges.watch(related).getCached()).toBeDefined());
    await act(async () => {});
    expect(row("b").hasAttribute("data-droppable")).toBe(false);
  });
});
