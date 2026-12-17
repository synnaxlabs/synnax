// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Select } from "@synnaxlabs/lyra/select";
import { Flux } from "@synnaxlabs/pluto";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useEffect } from "react";
import { describe, expect, it } from "vitest";

import { Tree } from "@/feature/range/tree";
import { createTestLabel } from "@/platform/label/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { createConsoleWrapper, HaulProvider, renderSuspended } from "@/testutil";

const client = createTestClient();

const noop = () => {};

/** The ranges with the label as roots, in name order. */
const Harness = ({ label }: { label: label.Key }): ReactElement => {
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
      <Tree.Layout
        layout="tree"
        nodes={tree.nodes}
        expanded={expanded}
        onExpand={toggle}
        more={tree.more}
      />
    </Select.Frame>
  );
};

const renderTree = async (label: label.Key, names: string[]): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  await renderSuspended(
    <HaulProvider>
      <Harness label={label} />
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
  it("should make the dropped range a child of the target", async () => {
    const label = await createLabel();
    const a = await createTestRange(client, { name: "a", labels: [label] });
    const b = await createTestRange(client, { name: "b", labels: [label] });
    await renderTree(label, ["a", "b"]);
    drag("a");
    await waitFor(() => expect(row("b").hasAttribute("data-droppable")).toBe(true));
    expect(row("a").hasAttribute("data-droppable")).toBe(false);
    fireEvent.dragEnter(row("b"));
    expect(row("b").hasAttribute("data-drag-over")).toBe(true);
    fireEvent.drop(row("b"), { dataTransfer: new DataTransfer() });
    await waitFor(async () =>
      expect((await client.ranges.retrieve(a.key)).parent).toBe(b.key),
    );
  });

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
});
