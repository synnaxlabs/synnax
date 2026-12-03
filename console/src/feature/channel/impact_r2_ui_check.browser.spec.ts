// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel as channelClient } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import {
  createReadTask,
  createVirtualChannel,
  openDelete,
  waitForDelete,
} from "@/feature/channel/testutil";
import { findLastButton } from "@/platform/modals/testutil";

const client = createTestClient();

describe("impact dialog round 2 ui check", () => {
  it("should keep focus in the dialog when an apply from a check fails", async () => {
    const ch = await createVirtualChannel(client);
    await createReadTask(client, [ch.key]);
    const userClient = await createTestClientWithPolicy(client, {
      name: uniqueName("impact"),
      objects: [channelClient.resourceID(ch.key)],
      actions: ["retrieve", "delete"],
    });
    await openDelete(userClient, [ch]);
    const blocks = await screen.findByRole("region", { name: "Blocks the delete" });
    const hidden = within(blocks).getByRole("checkbox", {
      name: "1 record you cannot see Delete too",
    });
    hidden.focus();
    await userEvent.keyboard(" ");
    await waitForDelete();
    expect(hidden).toHaveFocus();
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    await screen.findByText(`Cannot delete channel ${ch.name}`);
    expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true);
  });

  it("should dim the label of a check while the delete applies", async () => {
    const ch = await createVirtualChannel(client);
    const task = await createReadTask(client, [ch.key]);
    await openDelete(client, [ch]);
    const check = await screen.findByRole("checkbox", {
      name: `${task.name} Delete too`,
    });
    fireEvent.click(check);
    await waitForDelete();
    const label = screen.getByText("Delete too", { selector: "label" });
    const before = getComputedStyle(label).color;
    fireEvent.click(findLastButton("Delete"));
    expect(check).toBeDisabled();
    expect(getComputedStyle(label).color).not.toBe(before);
  });
});
