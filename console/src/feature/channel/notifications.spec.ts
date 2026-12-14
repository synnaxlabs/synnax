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

import { Channel } from "@/feature/channel";
import { createCalculation } from "@/feature/channel/testutil";
import {
  renderForward,
  settleWrites,
  writeStatus,
} from "@/platform/notifications/testutil";

const client = createTestClient();
const RULES = { calculation: Channel.CALCULATION_NOTIFICATION_RULE };

describe("Channel.CALCULATION_NOTIFICATION_RULE", () => {
  it("should notify a calculation warning at once", async () => {
    await renderForward(client, RULES);
    const message = await writeStatus(
      client,
      await createCalculation(client),
      "warning",
    );
    await settleWrites(client);
    expect(screen.getByText(message)).toBeTruthy();
  });

  it("should not notify a calculation status that is not a problem", async () => {
    await renderForward(client, RULES);
    const message = await writeStatus(client, await createCalculation(client), "info");
    await settleWrites(client);
    expect(screen.queryByText(message)).toBeNull();
  });
});
