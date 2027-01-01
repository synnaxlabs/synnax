// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import type { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { CaptureStatuses, createConsoleWrapper, HaulProvider } from "@/testutil";

const client = createTestClient();

type Result = Device.BrowseResult<Device.BrowserNode>;

const NodeItem = (props: Tree.ItemRenderProps<string>) => (
  <Device.BrowserItem
    {...props}
    haulType="node"
    createHaulItem={() => null}
    createPreview={() => <span />}
    resolveIcon={() => undefined}
  />
);

const nodeItem = Component.renderProp(NodeItem);

interface RenderRefreshedParams {
  /** What each load of the first nodes answers, in order. */
  roots: Result[];
  /** What the nodes under the node called Old answer, after the refresh. */
  children: Result;
}

/** Opens the node called Old, refreshes the tree, then answers what is under Old. */
const renderRefreshed = async ({ roots, children }: RenderRefreshedParams) => {
  const { wrapper } = await createConsoleWrapper({ client });
  const statuses: Status.NotificationSpec[] = [];
  const opened = Promise.withResolvers<Result>();
  render(
    <HaulProvider>
      <Device.Browser
        name="Device"
        browse={async (_, parent) =>
          parent == null ? roots.shift()! : await opened.promise
        }
        failureMessage="Failed to browse"
        noun="node"
        truncatedDescription=""
        matches={() => true}
        placeholder="Filter"
        unmatchedMessage=""
      >
        {nodeItem}
      </Device.Browser>
      <CaptureStatuses
        onStatuses={(next) => statuses.splice(0, statuses.length, ...next)}
      />
    </HaulProvider>,
    { wrapper },
  );
  fireEvent.click(await screen.findByText("Old"));
  fireEvent.click(screen.getByRole("button"));
  await screen.findByText("New");
  await act(async () => {
    opened.resolve(children);
    await opened.promise;
  });
  return {
    items: screen.getAllByRole("treeitem").map((item) => item.textContent),
    statuses,
  };
};

describe("Browser", () => {
  it("should drop what is under a node that a refresh removed", async () => {
    const { items, statuses } = await renderRefreshed({
      roots: [
        { nodes: [{ key: "old", name: "Old" }] },
        { nodes: [{ key: "new", name: "New" }] },
      ],
      children: { nodes: [{ key: "child", name: "Child" }] },
    });
    expect(items).toEqual(["New"]);
    expect(statuses).toEqual([]);
  });

  it("should not put a node back as it was before a refresh", async () => {
    const { items, statuses } = await renderRefreshed({
      roots: [
        { nodes: [{ key: "tank", name: "Old" }] },
        { nodes: [{ key: "tank", name: "New" }] },
      ],
      children: { nodes: [], truncatedAt: 1, warning: "Stale" },
    });
    expect(items).toEqual(["New"]);
    expect(statuses).toEqual([]);
  });
  it("should keep what is under a node after its parent opens again", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    const tree: Record<string, Result> = {
      "": { nodes: [{ key: "tank", name: "Tank" }] },
      tank: { nodes: [{ key: "valve", name: "Valve" }] },
      valve: { nodes: [{ key: "seal", name: "Seal", leaf: true }] },
    };
    const browsed: string[] = [];
    render(
      <HaulProvider>
        <Device.Browser
          name="Device"
          browse={async (_, parent) => {
            browsed.push(parent?.key ?? "");
            return tree[parent?.key ?? ""];
          }}
          failureMessage="Failed to browse"
          noun="node"
          truncatedDescription=""
          matches={() => true}
          placeholder="Filter"
          unmatchedMessage=""
        >
          {nodeItem}
        </Device.Browser>
      </HaulProvider>,
      { wrapper },
    );
    fireEvent.click(await screen.findByText("Tank"));
    fireEvent.click(await screen.findByText("Valve"));
    await screen.findByText("Seal");
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.click(screen.getByText("Tank"));
    await screen.findByText("Valve");
    expect(browsed).toEqual(["", "tank", "valve"]);
    expect(screen.getAllByRole("treeitem").map((item) => item.textContent)).toEqual([
      "Tank",
      "Valve",
      "Seal",
    ]);
  });
});
