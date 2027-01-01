// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  focusTab,
  primePanel,
} from "@/platform/panel/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("Panel.useOpenBeside", () => {
  it("should split the leaf of the focused tab and put the resource to its right", async () => {
    const viewTabKey = uuid.create();
    const existing = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: viewTabKey, type: "placeholder" }],
    });
    const { wrapper, store } = await createPanelWrapper({ client });
    focusTab(store, existing.key, viewTabKey);
    await primePanel(wrapper, existing.key);
    const { result } = renderHook(() => Panel.useOpenBeside(), { wrapper });
    const id = ranger.resourceID((await createTestRange(client)).key);
    await act(async () => result.current(id));
    await waitFor(async () => {
      const { root } = await client.panels.retrieve(existing.key);
      if (root.variant !== "split") throw new Error("root did not split");
      expect(panel.findTab(root.first, viewTabKey)).toBeDefined();
      expect(panel.findTabByResource(root.last, id)).toBeDefined();
    });
  });

  it("should open the resource as a plain open does with no focused tab", async () => {
    const { wrapper, store } = await createPanelWrapper({ client });
    const { result } = renderHook(() => Panel.useOpenBeside(), { wrapper });
    const id = ranger.resourceID((await createTestRange(client)).key);
    await act(async () => result.current(id));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(id);
    const panelKey = Session.Panel.selectSelected(store.getState());
    if (panelKey == null) throw new Error("no panel selected");
    const { root } = await client.panels.retrieve(panelKey);
    expect(root.variant).toBe("leaf");
  });
});
