// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { createConsoleWrapper, renderLinkHook } from "@/testutil";

const client = createTestClient();

describe("Serial.Port.useLink", () => {
  it("should open the connect form of the linked port", async () => {
    const rack = await createPortRack(client);
    const port = await createPort(client, rack.key);
    const { handler, modals } = await renderLinkHook(Serial.Port.useLink);
    await handler({ client, key: port.key });
    const [entry] = modals.getState();
    expect(entry).toBeDefined();
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(
        <Dialog.Frame variant="modal" visible>
          {entry.render()}
        </Dialog.Frame>,
        { wrapper },
      );
    });
    expect(await screen.findByDisplayValue("/dev/ttyUSB0")).toBeTruthy();
  });
});
