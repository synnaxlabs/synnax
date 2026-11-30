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
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Serial } from "@/feature/serial";
import { createSerialDevice } from "@/feature/serial/testutil";
import { createDeviceResource, renderMenuItem } from "@/platform/device/testutil";
import {
  createBaseProps,
  createSelection,
  createState,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("Serial.ContextMenuItems", () => {
  it("should create a read task draft bound to the device", async () => {
    const dev = await createSerialDevice(client);
    const resource = createDeviceResource(dev);
    const { store } = await renderMenuItem(
      <Serial.ContextMenuItems
        {...createBaseProps({ client, store: await createTestStore() })}
        selection={createSelection({ ids: [resource.id] })}
        state={createState([resource])}
        onConfigure={vi.fn()}
      />,
      { client },
    );
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText("Create read task"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const read = await client.tasks.retrieve({ key: tab.resource.key });
    expect(read.type).toBe(Serial.Task.READ_TYPE);
    expect(read.config).toMatchObject({ device: dev.key });
  });
});
