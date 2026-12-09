// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Device } from "@/platform/device";
import { renderMenuItem } from "@/platform/device/testutil";

const client = createTestClient();

const create = vi.fn();

const Item = Device.createTaskContextMenuItem({
  itemKey: "read",
  label: "Create Read Task",
  useCreate: () => create,
});

describe("createTaskContextMenuItem", () => {
  beforeEach(() => create.mockClear());

  it("should carry its item key", () => {
    expect(Item.itemKey).toBe("read");
  });

  it("should render nothing without task-create permission", async () => {
    await renderMenuItem(<Item deviceKey="dev" />);
    expect(screen.queryByText("Create Read Task")).toBeNull();
  });

  it("should create the task with the key of the device", async () => {
    await renderMenuItem(<Item deviceKey="dev" />, { client });
    fireEvent.click(await screen.findByText("Create Read Task"));
    expect(create).toHaveBeenCalledWith({ deviceKey: "dev" });
  });

  it("should run beforeCreate before it creates the task", async () => {
    const order: string[] = [];
    create.mockImplementation(() => order.push("create"));
    await renderMenuItem(
      <Item deviceKey="dev" beforeCreate={() => order.push("before")} />,
      { client },
    );
    fireEvent.click(await screen.findByText("Create Read Task"));
    await waitFor(() => expect(order).toEqual(["before", "create"]));
  });
});
