// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createSocket } from "@/feature/udp/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

describe("UDP.Socket.Select", () => {
  it("should show no connection state for the selected socket", async () => {
    const socket = await createSocket(client);
    await renderWithDeviceForm(<UDP.Socket.Select />, {
      deviceKey: socket.key,
      client,
    });
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(socket.name));
    expect(screen.queryByText("Disconnected")).toBeNull();
    expect(screen.queryByText("Connected")).toBeNull();
  });

  it("should offer the sockets of the edited record's project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const rack = await createRack(client);
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.udp.sockets.create({
          rack: rack.key,
          name,
          local: { port: 5032 },
          project,
        }),
    );
    await renderWithDeviceForm(<UDP.Socket.Select />, {
      deviceKey: "",
      client,
      project: own.key,
    });
    fireEvent.click(await findDialogTrigger());
    await expectScopedOptions(prefix, "Search devices...");
  });

  it("should list a socket at the address it sends to", async () => {
    const socket = await createSocket(client);
    await client.udp.sockets.dispatch(
      socket.key,
      udp.socket.set({ path: ["remote"], value: { host: "10.0.0.7", port: 5031 } }),
    );
    await renderWithDeviceForm(<UDP.Socket.Select />, {
      deviceKey: socket.key,
      client,
    });
    fireEvent.click(await findDialogTrigger());
    const row = await screen.findByRole("option", { name: new RegExp(socket.name) });
    expect(row.textContent).toContain("10.0.0.7");
    expect(row.textContent).toContain("5031");
  });
});
