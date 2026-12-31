// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import type { z } from "zod";

import { Status } from "@/status";

type DetailsSchema = z.ZodObject<{ connected: z.ZodBoolean }>;

describe("ConnectionBadge", () => {
  it("should show the message and the description in its tooltip", async () => {
    const s = status.create<DetailsSchema>({
      variant: "error",
      message: "Health check failed",
      description: "The server returned 503.",
      details: { connected: true },
    });
    const c = await renderThemed(
      <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
        <Status.ConnectionBadge status={s} />
      </Tooltip.Config>,
    );
    await userEvent.hover(c.getByText("Connected"));
    await expect
      .poll(() => document.querySelector(".lyra-tooltip")?.textContent)
      .toBe("Health check failedThe server returned 503.");
  });

  it("should show the message of a disabled status in its tooltip", async () => {
    const s = status.create<DetailsSchema>({
      variant: "disabled",
      message: "Device disabled",
      details: { connected: false },
    });
    const c = await renderThemed(
      <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
        <Status.ConnectionBadge status={s} />
      </Tooltip.Config>,
    );
    await userEvent.hover(c.getByText("Disconnected"));
    await expect
      .poll(() => document.querySelector(".lyra-tooltip")?.textContent)
      .toBe("Device disabled");
  });

  it("should show no tooltip that only repeats the badge", async () => {
    const s = status.create<DetailsSchema>({
      variant: "success",
      message: "Device connected",
      details: { connected: true },
    });
    const c = await renderThemed(
      <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
        <Status.ConnectionBadge status={s} />
      </Tooltip.Config>,
    );
    await userEvent.hover(c.getByText("Connected"));
    await sleep.sleep(TimeSpan.milliseconds(100));
    expect(document.querySelector(".lyra-tooltip")).toBeNull();
  });

  it("should show the description of a success status in its tooltip", async () => {
    const s = status.create<DetailsSchema>({
      variant: "success",
      message: "Connected",
      description: "500 kbit/s.",
      details: { connected: true },
    });
    const c = await renderThemed(
      <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
        <Status.ConnectionBadge status={s} />
      </Tooltip.Config>,
    );
    await userEvent.hover(c.getByText("Connected"));
    await expect
      .poll(() => document.querySelector(".lyra-tooltip")?.textContent)
      .toBe("Connected500 kbit/s.");
  });

  it("should show no tooltip for a device without a status", async () => {
    const c = await renderThemed(
      <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
        <Status.ConnectionBadge />
      </Tooltip.Config>,
    );
    await userEvent.hover(c.getByText("Unknown"));
    await sleep.sleep(TimeSpan.milliseconds(100));
    expect(document.querySelector(".lyra-tooltip")).toBeNull();
  });
});
