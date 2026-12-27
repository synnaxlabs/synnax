// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Panel as PlutoPanel } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { Editor } from "@/feature/arc/editor";
import { createResourceTab } from "@/platform/panel/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const { Toolbar } = Editor.TABS[arc.TYPE_RESOURCE_ID.type];

await Toolbar.preload();

const renderToolbar = async (arcKey: string): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  const { panelKey, tabKey } = await createResourceTab(client, arc.resourceID(arcKey));
  await act(async () => {
    render(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <Suspense fallback={null}>
            <Toolbar />
          </Suspense>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper },
    );
  });
};

describe("arc editor toolbar", () => {
  it("renders the text toolbar for a text-mode arc", async () => {
    const arc = await client.arcs.create({
      name: uniqueName("arc"),
      type: "automation",
      source: { mode: "text", text: { raw: "x = 1" } },
    });
    await renderToolbar(arc.key);
    expect(await screen.findByText(arc.name)).toBeTruthy();
    expect(await screen.findByText("No content")).toBeTruthy();
  });

  it("renders the toolbar for a graph-mode arc", async () => {
    const arc = await client.arcs.create({
      name: uniqueName("arc"),
      type: "automation",
      source: { mode: "graph" },
    });
    await renderToolbar(arc.key);
    expect(await screen.findByText(arc.name)).toBeTruthy();
  });
});
