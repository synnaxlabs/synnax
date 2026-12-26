// Copyright 2026 Synnax Labs, Inc.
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
import { act, fireEvent, render, screen } from "@testing-library/react";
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

describe("Browser", () => {
  it("should drop what is under a node that a refresh removed", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    const statuses: Status.NotificationSpec[] = [];
    const roots: Result[] = [
      { nodes: [{ key: "old", name: "Old" }] },
      { nodes: [{ key: "new", name: "New" }] },
    ];
    const children = Promise.withResolvers<Result>();
    render(
      <HaulProvider>
        <Device.Browser
          name="Device"
          browse={async (_, parent) =>
            parent == null ? roots.shift()! : await children.promise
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
      children.resolve({ nodes: [{ key: "child", name: "Child" }] });
      await children.promise;
    });
    expect(screen.getAllByRole("treeitem").map((item) => item.textContent)).toEqual([
      "New",
    ]);
    expect(statuses).toEqual([]);
  });
});
