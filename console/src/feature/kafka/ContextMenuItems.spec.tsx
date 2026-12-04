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
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createDeviceResource, renderMenuItem } from "@/platform/device/testutil";
import {
  createBaseProps,
  createSelection,
  createState,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const renderItems = async () => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  // A task takes a cluster key, so the device has the key of one.
  const dev = await client.devices.create({
    key: uuid.create(),
    name: uniqueName("kafka_dev"),
    make: "kafka",
    model: "cluster",
    location: "localhost:9092",
    rack: rack.key,
    configured: true,
    properties: {},
  });
  const propsStore = await createTestStore();
  const resource = createDeviceResource(dev);
  const handle = await renderMenuItem(
    <Kafka.ContextMenuItems
      {...createBaseProps({ client, store: propsStore })}
      selection={createSelection({ ids: [resource.id] })}
      state={createState([resource])}
      onConfigure={vi.fn()}
    />,
    { client },
  );
  const proj = await client.projects.create({ name: uniqueName("proj") });
  handle.store.dispatch(Session.Project.select(proj.key));
  return { ...handle, dev };
};

describe("Kafka.ContextMenuItems", () => {
  it("should create read and write task drafts bound to the cluster", async () => {
    const { store, dev } = await renderItems();
    fireEvent.click(await screen.findByText("Create read task"));
    const readTab = await resolveFocusedTab(store, client);
    if (readTab.variant !== "resource") throw new Error("expected a resource tab");
    expect(readTab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const read = await client.tasks.retrieve({ key: readTab.resource.key });
    expect(read.type).toBe(Kafka.Task.READ_TYPE);
    expect(read.config).toMatchObject({ device: dev.key });
    fireEvent.click(screen.getByText("Create write task"));
    const writeTab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.key !== readTab.resource.key,
    );
    if (writeTab.variant !== "resource") throw new Error("expected a resource tab");
    const write = await client.tasks.retrieve({ key: writeTab.resource.key });
    expect(write.type).toBe(Kafka.Task.WRITE_TYPE);
    expect(write.config).toMatchObject({ device: dev.key });
  });
});
