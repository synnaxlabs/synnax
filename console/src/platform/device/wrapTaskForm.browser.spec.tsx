// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Device } from "@/platform/device";
import { renderWithDeviceForm } from "@/platform/device/testutil";

const client = createTestClient();

const Form = Device.wrapTaskForm({
  use: ({ key }) => ({ key, name: "Test server", configured: false }),
  resourceID: opcua.server.resourceID,
  useConfigure: () => () => {},
  useNoneSelected: () => ({
    source: {
      retrieve: async () => await Promise.resolve({ rack: 0, configured: false }),
      Any: ({ children }) => children(false),
    },
    emptyContent: "No OPC UA servers",
    connect: { title: "OPC UA server", open: async () => null },
  }),
  Content: () => <p>content</p>,
});

describe("wrapTaskForm", () => {
  it("should check update access on the resource the form gives", async () => {
    const limited = await createTestClientWithPolicy(client, {
      name: "opcua server update",
      objects: [opcua.server.TYPE_RESOURCE_ID],
      actions: ["retrieve", "update"],
    });
    onTestFinished(async () => await limited.close());
    await renderWithDeviceForm(<Form />, { deviceKey: uuid.create(), client: limited });
    expect(await screen.findByText("Configure Test server")).toBeTruthy();
  });

  it("should offer no configure action without update access", async () => {
    const limited = await createTestClientWithPolicy(client, {
      name: "opcua server read",
      objects: [opcua.server.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    onTestFinished(async () => await limited.close());
    await renderWithDeviceForm(<Form />, { deviceKey: uuid.create(), client: limited });
    expect(await screen.findByText(/Test server/)).toBeTruthy();
    expect(screen.queryByText("Configure Test server")).toBeNull();
  });
});
