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

/** Renders a browser on browse, with each node a button to open and close it. */
const renderBrowser = async (
  browse: Device.BrowserProps<Device.BrowserNode>["browse"],
) => {
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <HaulProvider>
      <Device.Browser
        name="Device"
        browse={browse}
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
};

const items = () => screen.getAllByRole("treeitem").map((item) => item.textContent);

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

  it("should load a node with a warning again when it opens again", async () => {
    const answers: Record<string, Result[]> = {
      "": [{ nodes: [{ key: "tank", name: "Tank" }] }],
      tank: [
        { nodes: [{ key: "valve", name: "Valve" }], warning: "Partial" },
        {
          nodes: [
            { key: "valve", name: "Valve" },
            { key: "pump", name: "Pump" },
          ],
        },
      ],
    };
    const browsed: string[] = [];
    await renderBrowser(async (_, parent) => {
      browsed.push(parent?.key ?? "");
      return answers[parent?.key ?? ""].shift()!;
    });
    fireEvent.click(await screen.findByText("Tank"));
    await screen.findByText("Valve");
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.click(screen.getByText("Tank"));
    await screen.findByText("Pump");
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.click(screen.getByText("Tank"));
    await screen.findByText("Pump");
    expect(browsed).toEqual(["", "tank", "tank"]);
    expect(items()).toEqual(["Tank", "Valve", "Pump"]);
  });

  it("should keep what is under a child when a node with a warning loads again", async () => {
    const answers: Record<string, Result[]> = {
      "": [{ nodes: [{ key: "tank", name: "Tank" }] }],
      tank: [
        { nodes: [{ key: "valve", name: "Valve" }], warning: "Partial" },
        {
          nodes: [
            { key: "valve", name: "Valve" },
            { key: "pump", name: "Pump" },
          ],
        },
      ],
      valve: [{ nodes: [{ key: "seal", name: "Seal", leaf: true }] }],
    };
    const browsed: string[] = [];
    await renderBrowser(async (_, parent) => {
      browsed.push(parent?.key ?? "");
      return answers[parent?.key ?? ""].shift()!;
    });
    fireEvent.click(await screen.findByText("Tank"));
    fireEvent.click(await screen.findByText("Valve"));
    await screen.findByText("Seal");
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.click(screen.getByText("Tank"));
    await screen.findByText("Pump");
    expect(items()).toEqual(["Tank", "Valve", "Seal", "Pump"]);
    fireEvent.click(screen.getByText("Valve"));
    await waitFor(() => expect(screen.queryByText("Seal")).toBeNull());
    fireEvent.click(screen.getByText("Valve"));
    await screen.findByText("Seal");
    expect(browsed).toEqual(["", "tank", "valve", "tank"]);
  });

  it("should keep the mark on a child when its parent loads again", async () => {
    const answers: Record<string, Result[]> = {
      "": [{ nodes: [{ key: "tank", name: "Tank" }] }],
      tank: [
        { nodes: [{ key: "valve", name: "Valve" }], warning: "Partial tank" },
        { nodes: [{ key: "valve", name: "Valve" }] },
      ],
      valve: [
        {
          nodes: [{ key: "seal", name: "Seal", leaf: true }],
          warning: "Partial valve",
        },
      ],
    };
    await renderBrowser(async (_, parent) => answers[parent?.key ?? ""].shift()!);
    fireEvent.click(await screen.findByText("Tank"));
    fireEvent.click(await screen.findByText("Valve"));
    await screen.findByText("Seal");
    expect(screen.getByLabelText("Partial valve")).toBeDefined();
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.click(screen.getByText("Tank"));
    await waitFor(() => expect(screen.queryByLabelText("Partial tank")).toBeNull());
    expect(items()).toEqual(["Tank", "Valve", "Seal"]);
    expect(screen.getByLabelText("Partial valve")).toBeDefined();
  });

  it("should load a node once when it opens again before it loads", async () => {
    const tank = Promise.withResolvers<Result>();
    const browsed: string[] = [];
    await renderBrowser(async (_, parent) => {
      browsed.push(parent?.key ?? "");
      if (parent == null) return { nodes: [{ key: "tank", name: "Tank" }] };
      if (parent.key === "tank") return await tank.promise;
      return { nodes: [{ key: "seal", name: "Seal", leaf: true }] };
    });
    fireEvent.click(await screen.findByText("Tank"));
    fireEvent.click(screen.getByText("Tank"));
    fireEvent.click(screen.getByText("Tank"));
    await act(async () => {
      tank.resolve({ nodes: [{ key: "valve", name: "Valve" }] });
      await tank.promise;
    });
    fireEvent.click(await screen.findByText("Valve"));
    await screen.findByText("Seal");
    expect(browsed).toEqual(["", "tank", "valve"]);
    expect(items()).toEqual(["Tank", "Valve", "Seal"]);
  });
});
