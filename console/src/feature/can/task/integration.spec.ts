// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { select } from "@/platform/selector/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("CAN task integration", () => {
  it("should create each task while buses exist", async () => {
    await createBus(client, (await createBusRack(client)).key);
    const { wrapper, store } = await createConsoleWrapper({ client });
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    let prev: string | undefined;
    for (const selectable of CAN.Task.INTEGRATION.selectables) {
      select(selectable, wrapper);
      const tab = await resolveFocusedTab(store, client, ({ key }) => key !== prev);
      prev = tab.key;
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
      const created = await client.tasks.retrieve({ key: tab.resource.key });
      expect(created.type).toBe(selectable.type);
    }
  });
});
