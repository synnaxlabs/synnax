// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, rack, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/platform/device";
import { CreateGrantProbe, renderWithDeviceForm } from "@/platform/device/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const path = deep.path<{ rack: number; config: { device: string } }>();

const FormProbe = (): ReactElement => {
  const deviceKey = Form.useFieldValue(path.config.device);
  const rack = Form.useFieldValue(path.rack, { optional: true });
  return <div>{`device:${deviceKey} rack:${rack ?? "none"}`}</div>;
};
FormProbe.displayName = "FormProbe";

const RESOURCE = channel.TYPE_RESOURCE_ID;

interface RenderNoneSelectedOptions {
  /** Whether a device exists. */
  any?: boolean;
  open?: Device.SelectConnect["open"];
  retrieve?: Device.NoneSelectedSource["retrieve"];
  onConfigure?: Device.NoneSelectedProps["onConfigure"];
  mode?: Form.Mode;
  /** The client that renders the form. The test client when absent. */
  as?: Synnax;
}

const renderNoneSelected = async ({
  any = false,
  open = vi.fn(async () => await Promise.resolve(null)),
  retrieve = vi.fn(),
  onConfigure = vi.fn(),
  mode,
  as = client,
}: RenderNoneSelectedOptions = {}): ReturnType<typeof renderWithDeviceForm> =>
  await renderWithDeviceForm(
    <>
      <Device.NoneSelected
        emptyContent="No test devices connected"
        connect={{ title: "test hardware", open, resource: RESOURCE }}
        source={{ Any: ({ children }) => children(any), retrieve }}
        onConfigure={onConfigure}
      />
      <FormProbe />
      <CreateGrantProbe resource={RESOURCE} />
    </>,
    { deviceKey: "", client: as, mode },
  );

const DEVICE = { key: "dev-key", name: "My Device" };

describe("device empty states", () => {
  describe("NoneSelected", () => {
    it("should offer to connect a device when no device exists", async () => {
      const open = vi.fn(async () => await Promise.resolve(null));
      await renderNoneSelected({ open });
      await screen.findByText("No test devices connected");
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await waitFor(() => expect(open).toHaveBeenCalledTimes(1));
      expect(screen.getByText("device: rack:none")).toBeTruthy();
    });

    it("should select the device that its connect action resolves with", async () => {
      const onConfigure = vi.fn();
      const retrieve = vi.fn(async () => ({ rack: 7, configured: true }));
      await renderNoneSelected({ open: async () => "dev-key", retrieve, onConfigure });
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await screen.findByText("device:dev-key rack:7");
      expect(retrieve).toHaveBeenCalledWith(client, "dev-key");
      expect(onConfigure).not.toHaveBeenCalled();
    });

    it("should configure a connected device that is not configured", async () => {
      const onConfigure = vi.fn();
      const retrieve = vi.fn(async () => ({ rack: 7, configured: false }));
      await renderNoneSelected({ open: async () => "dev-key", retrieve, onConfigure });
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await waitFor(() => expect(onConfigure).toHaveBeenCalledWith("dev-key"));
    });

    it("should prompt to select a device when one exists", async () => {
      await renderNoneSelected({ any: true });
      const message = await screen.findByText("No device selected");
      expect(within(message).getByText("Select device")).toBeTruthy();
      expect(screen.queryByText("Connect test hardware")).toBeNull();
    });

    it("should not offer to connect a device in a read-only form", async () => {
      await renderNoneSelected({ mode: "preview" });
      await screen.findByText("No test devices connected");
      expect(screen.queryByText("Connect test hardware")).toBeNull();
    });

    it("should offer to connect when the client may create the connect resource", async () => {
      await renderNoneSelected({
        as: await createTestClientWithGrants(client, { create: [RESOURCE] }),
      });
      expect(await screen.findByText("Connect test hardware")).toBeTruthy();
    });

    it("should not offer to connect when the client may not create the connect resource", async () => {
      await renderNoneSelected({
        as: await createTestClientWithGrants(client, {
          create: [rack.TYPE_RESOURCE_ID],
        }),
      });
      await screen.findByText("No test devices connected");
      await screen.findByText("create granted:false");
      expect(screen.queryByText("Connect test hardware")).toBeNull();
    });

    it("should not offer to select a device in a read-only form", async () => {
      await renderNoneSelected({ any: true, mode: "preview" });
      const message = await screen.findByText("No device selected");
      expect(within(message).queryByText("Select device")).toBeNull();
    });
  });

  it("should prompt to configure and hand the device key to onConfigure", () => {
    const onConfigure = vi.fn();
    render(
      <Device.Unconfigured device={DEVICE} canConfigure onConfigure={onConfigure} />,
    );
    expect(screen.getByText(`${DEVICE.name} is not configured`)).toBeTruthy();
    fireEvent.click(screen.getByText(`Configure ${DEVICE.name}`));
    expect(onConfigure).toHaveBeenCalledWith(DEVICE.key);
  });

  it("should hide the configure action when configuration is not allowed", () => {
    render(
      <Device.Unconfigured
        device={DEVICE}
        canConfigure={false}
        onConfigure={vi.fn()}
      />,
    );
    expect(screen.getByText(`${DEVICE.name} is not configured`)).toBeTruthy();
    expect(screen.queryByText(`Configure ${DEVICE.name}`)).toBeNull();
  });
});
