// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  focusTab,
} from "@/platform/panel/testutil";
import { createTestRange } from "@/platform/range/testutil";

const client = createTestClient();

describe("Panel.useFocusedResource", () => {
  it("should follow the resource of the focused tab", async () => {
    const id = ranger.resourceID((await createTestRange(client)).key);
    const [resourceTabKey, viewTabKey] = [uuid.create(), uuid.create()];
    const existing = await createServerPanel(client, {
      variant: "leaf",
      tabs: [
        { variant: "resource", key: resourceTabKey, resource: id },
        { variant: "view", key: viewTabKey, type: "placeholder" },
      ],
    });
    const { wrapper, store } = await createPanelWrapper({ client });
    focusTab(store, existing.key, resourceTabKey);
    const { result } = renderHook(() => Panel.useFocusedResource(), { wrapper });
    await waitFor(() => expect(result.current).toEqual(id));
    act(() => focusTab(store, existing.key, viewTabKey));
    await waitFor(() => expect(result.current).toBeUndefined());
    act(() => focusTab(store, existing.key, resourceTabKey));
    await waitFor(() => expect(result.current).toEqual(id));
  });
});
