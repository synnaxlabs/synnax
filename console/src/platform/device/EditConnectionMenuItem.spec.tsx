// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua, type resource, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Device } from "@/platform/device";
import { renderMenuItem } from "@/platform/device/testutil";
import { createSelection } from "@/platform/tree/testutil";

const client = createTestClient();

const idFor = (key: string) => opcua.server.resourceID(key);

const renderItem = async (
  ids: resource.ID[],
  itemClient: Synnax | null = client,
  onConfigure = vi.fn(),
) => {
  await renderMenuItem(
    <Device.EditConnectionMenuItem
      selection={createSelection({ ids })}
      onConfigure={onConfigure}
    />,
    { client: itemClient },
  );
  return onConfigure;
};

describe("EditConnectionMenuItem", () => {
  it("should render nothing when nothing is selected", async () => {
    await renderItem([]);
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should render nothing when more than one resource is selected", async () => {
    await renderItem([idFor("dev_1"), idFor("dev_2")]);
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should render nothing without update permission", async () => {
    await renderItem([idFor("dev_42")], null);
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should check update access on the type of the selected resource", async () => {
    const limited = await createTestClientWithPolicy(client, {
      name: "opcua server update",
      objects: [opcua.server.TYPE_RESOURCE_ID],
      actions: ["retrieve", "update"],
    });
    onTestFinished(async () => await limited.close());
    const key = uuid.create();
    const onConfigure = await renderItem([idFor(key)], limited);
    fireEvent.click(await screen.findByText("Edit connection"));
    expect(onConfigure).toHaveBeenCalledWith(key);
  });

  it("should invoke onConfigure with the selected device key when clicked", async () => {
    const onConfigure = await renderItem([idFor("dev_42")]);
    fireEvent.click(await screen.findByText("Edit connection"));
    expect(onConfigure).toHaveBeenCalledWith("dev_42");
  });
});
