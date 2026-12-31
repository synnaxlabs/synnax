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

import { renderPalette } from "@/feature/command/testutil";
import { Kafka } from "@/feature/kafka";

const client = createTestClient();

describe("Kafka.Cluster commands", () => {
  it("should open the typed cluster form from the connect command", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: [Kafka.Cluster.CONNECT_COMMAND],
      client,
    });
    await openCommandPalette("Connect Kafka");
    await selectCommand("Connect Kafka cluster");
    expect(await screen.findByPlaceholderText("Cluster name")).toBeTruthy();
  });
});
