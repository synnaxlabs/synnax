// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  findTreeRowIcon,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("channel tree", () => {
  it("should show the message and description of a calculation's status", async () => {
    const source = await client.channels.create({
      name: uniqueName("source"),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const calc = await client.calculations.create({
      name: uniqueName("calc"),
      expression: `return ${source.name} * 2`,
    });
    // The Core writes an error status to the calculation once its input is gone.
    await client.channels.delete(source.key);
    let description = "";
    await waitFor(async () => {
      const { status } = await client.calculations.retrieve({
        key: calc.key,
        includeStatus: true,
      });
      expect(status?.variant).toEqual("error");
      description = status?.description ?? "";
      expect(description).not.toEqual("");
    });
    const output = await client.channels.retrieve(calc.output);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.channels,
            query.keysRequest([output.key]),
            Tree.toResource("channel"),
          ),
        ]),
        ...Channel.TREE_ITEMS,
      },
    });
    let indicator: Element | null = null;
    await waitFor(async () => {
      indicator = await findTreeRowIcon(output.name, "status-concentric");
      expect(indicator).not.toBeNull();
    });
    if (indicator == null) throw new Error("the tree row shows no status");
    await userEvent.hover(indicator);
    const tooltip = await screen.findByRole("tooltip");
    await waitFor(() => {
      expect(tooltip.textContent).toContain("Failed to compile calculation");
      expect(tooltip.textContent).toContain(description);
    });
  });
});
