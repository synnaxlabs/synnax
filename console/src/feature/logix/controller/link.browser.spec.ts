// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("Logix.Controller.useLink", () => {
  it("should open the connect form of the linked controller", async () => {
    const { key, name } = await createController(client);
    await renderLinkedModal(Logix.Controller.useLink, client, key);
    expect(await screen.findByDisplayValue(name)).toBeTruthy();
  });
});
