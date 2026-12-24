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
import { screen } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { Editor } from "@/feature/arc/editor";
import { createResourceTab } from "@/platform/panel/testutil";
import { createConsoleWrapper, findIconButton, renderSuspended } from "@/testutil";

const client = createTestClient();

const { Content } = Editor.TABS[arc.TYPE_RESOURCE_ID.type];

await Content.preload();

describe("Arc editor", () => {
  it("shows that a graph Arc is not supported", async () => {
    const a = await client.arcs.create({
      name: uniqueName("arc"),
      type: "automation",
      source: { mode: "graph" },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    const { panelKey, tabKey } = await createResourceTab(client, arc.resourceID(a.key));
    const { container } = await renderSuspended(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <Suspense fallback={null}>
            <Content />
          </Suspense>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper },
    );
    expect(await screen.findByText("This graph Arc cannot be edited")).toBeDefined();
    expect(
      screen.getByText(
        "This Arc keeps working as it is. To change it, write it again as text. If your Core is older than 0.63, update it first: the update converts most graph Arcs. To see what the graph does, export it with the toolbar at the bottom: the file lists its nodes and connections.",
      ),
    ).toBeDefined();
    expect(await findIconButton(container, "play")).toBeDefined();
  });
});
