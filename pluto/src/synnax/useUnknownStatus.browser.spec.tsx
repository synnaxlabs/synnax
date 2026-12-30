// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, type rack, status } from "@synnaxlabs/client";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import type { z } from "zod";

import { Rack } from "@/rack";
import { Status } from "@/status";
import { Synnax } from "@/synnax";
import { createSynnaxWrapper } from "@/testutil";

const REACHED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const RETRYING: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "loading",
  message: "Reconnecting",
};
const UNREACHABLE: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  message: "Cannot reach Core",
  details: { ...connection.DEFAULT_STATUS.details, reason: "unreachable" },
};

type DetailsSchema = z.ZodObject<{ connected: z.ZodBoolean }>;

const createDeviceStatus = (
  variant: status.Variant,
  message: string,
): Status.ConnectionStatus =>
  status.create<DetailsSchema>({
    variant,
    message,
    details: { connected: variant === "success" },
  });

const DEVICE = createDeviceStatus("success", "Device connected");
const DISABLED_DEVICE = createDeviceStatus("disabled", "Device not connected");

const createRackStatus = (variant: status.Variant, message: string): rack.Status =>
  status.create<typeof rack.statusDetailsZ>({
    variant,
    message,
    details: { running: variant === "success" },
  });

/** Renders ui on a Core that answers, and lets the spec change the connection. */
const renderConnected = async (ui: ReactElement) => {
  const Wrapper = createSynnaxWrapper({ client: null });
  const at = (connectionStatus: connection.Status): ReactElement => (
    <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
      <Wrapper>
        <Synnax.TestProvider client={null} status={connectionStatus}>
          <p>Away</p>
          {ui}
        </Synnax.TestProvider>
      </Wrapper>
    </Tooltip.Config>
  );
  const c = await renderThemed(at(REACHED));
  return {
    ...c,
    setConnection: (next: connection.Status) => c.rerender(at(next)),
  };
};

const getIcon = (container: HTMLElement): SVGElement => {
  const icon = container.querySelector("svg");
  if (icon == null) throw new Error("expected an icon");
  return icon;
};

const expectTooltip = async (anchor: Element, text: string): Promise<void> => {
  await userEvent.hover(anchor);
  await expect
    .poll(() => document.querySelector(".lyra-tooltip")?.textContent)
    .toBe(text);
};

const unknownText = (last: string): string =>
  `Status unknownThe Console cannot reach the Core. The last status was "${last}".`;

interface IconCase {
  name: string;
  live: ReactElement;
  liveMessage: string;
  disabled: ReactElement;
  disabledMessage: string;
}

const ICONS: IconCase[] = [
  {
    name: "Status.Indicator",
    live: <Status.Indicator status={DEVICE} />,
    liveMessage: "Device connected",
    disabled: <Status.Indicator status={DISABLED_DEVICE} />,
    disabledMessage: "Device not connected",
  },
  {
    name: "Rack.StatusIndicator",
    live: (
      <Rack.StatusIndicator status={createRackStatus("success", "Driver running")} />
    ),
    liveMessage: "Driver running",
    disabled: (
      <Rack.StatusIndicator status={createRackStatus("disabled", "Driver disabled")} />
    ),
    disabledMessage: "Driver disabled",
  },
];

describe("useUnknownStatus", () => {
  describe.each(ICONS)("$name", (c) => {
    it("should turn gray while the Core is out of reach, then come back", async () => {
      const { container, setConnection } = await renderConnected(c.live);
      const color = (): string => getIcon(container).style.color;
      expect(color()).toBe(Base.VARIANT_COLORS.success);
      await setConnection(UNREACHABLE);
      expect(color()).toBe(Base.VARIANT_COLORS.disabled);
      await setConnection(RETRYING);
      expect(color()).toBe(Base.VARIANT_COLORS.disabled);
      await setConnection(REACHED);
      expect(color()).toBe(Base.VARIANT_COLORS.success);
    });

    it("should keep its status through a short drop", async () => {
      const { container, setConnection } = await renderConnected(c.live);
      await setConnection(RETRYING);
      expect(getIcon(container).style.color).toBe(Base.VARIANT_COLORS.success);
      await expectTooltip(getIcon(container), c.liveMessage);
    });

    it("should give the last status in its tooltip", async () => {
      const { container, setConnection } = await renderConnected(c.live);
      await setConnection(UNREACHABLE);
      await expectTooltip(getIcon(container), unknownText(c.liveMessage));
    });

    it("should call a disabled status unknown too", async () => {
      const { container, setConnection } = await renderConnected(c.disabled);
      await setConnection(UNREACHABLE);
      await expectTooltip(getIcon(container), unknownText(c.disabledMessage));
    });
  });

  it("should keep the status of a device that nothing monitors", async () => {
    const { container, setConnection } = await renderConnected(
      <Status.Indicator status={DISABLED_DEVICE} connectionless />,
    );
    await setConnection(UNREACHABLE);
    await expectTooltip(getIcon(container), "Device not connected");
  });

  describe("Status.ConnectionBadge", () => {
    it("should say unknown while the Core is out of reach, then come back", async () => {
      const c = await renderConnected(<Status.ConnectionBadge status={DEVICE} />);
      await expect.element(c.getByText("Connected")).toBeInTheDocument();
      await c.setConnection(RETRYING);
      await expect.element(c.getByText("Connected")).toBeInTheDocument();
      await c.setConnection(UNREACHABLE);
      const badge = c.getByText("Unknown").element();
      expect(Array.from(badge.classList)).toEqual(["lyra-badge"]);
      await expectTooltip(badge, unknownText("Device connected"));
      await c.setConnection(REACHED);
      await expect
        .element(c.getByText("Connected"))
        .toHaveClass("lyra--status-success");
    });

    it("should call a disabled status unknown too", async () => {
      const c = await renderConnected(
        <Status.ConnectionBadge status={DISABLED_DEVICE} />,
      );
      await expect.element(c.getByText("Disconnected")).toBeInTheDocument();
      await c.setConnection(UNREACHABLE);
      await expectTooltip(
        c.getByText("Unknown").element(),
        unknownText("Device not connected"),
      );
    });
  });
});
