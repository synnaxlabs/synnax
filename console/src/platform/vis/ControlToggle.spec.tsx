// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Control } from "@synnaxlabs/pluto";
import { fireEvent, render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Vis } from "@/platform/vis";
import { createControlRegistry } from "@/platform/vis/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  findIconButton,
  queryIconButton,
} from "@/testutil";

const client = createTestClient();

const Status = () => <output>{Control.useContext().status}</output>;

describe("Vis.ControlToggle", () => {
  const renderToggle = async (as = client, ...channels: number[]) => {
    const { wrapper } = await createConsoleWrapper({
      client: as,
      additionalRegistry: createControlRegistry(...channels),
    });
    return render(
      <Control.Controller name="View">
        <Vis.ControlToggle />
        <Status />
      </Control.Controller>,
      { wrapper },
    );
  };

  it("takes and returns control of the view", async () => {
    const { container, getByRole } = await renderToggle(client, 1);
    fireEvent.click(await findIconButton(container, "circle"));
    await waitFor(() => expect(getByRole("status").textContent).toEqual("acquired"));
    fireEvent.click(await findIconButton(container, "circle"));
    await waitFor(() => expect(getByRole("status").textContent).toEqual("released"));
  });

  it("shows nothing in a view that sends no command", async () => {
    const { container, findByRole } = await renderToggle();
    await findByRole("status");
    expect(queryIconButton(container, "circle")).toBeNull();
  });

  it("shows nothing to a person who cannot send commands", async () => {
    const viewer = await createTestClientWithGrants(client, {});
    const { container, findByRole } = await renderToggle(viewer, 1);
    await findByRole("status");
    await waitFor(() => expect(queryIconButton(container, "circle")).toBeNull());
  });

  it("offers control to a person who may write one channel of the view", async () => {
    const operator = await createTestClientWithGrants(client, {
      create: [framer.resourceID("1")],
    });
    const { container } = await renderToggle(operator, 1, 2);
    expect(await findIconButton(container, "circle")).toBeDefined();
  });
});
