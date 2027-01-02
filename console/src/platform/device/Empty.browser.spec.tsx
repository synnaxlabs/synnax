// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, ni, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Errors } from "@synnaxlabs/pluto";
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

interface Entry {
  key: string;
  name: string;
  rack: number;
  configured: boolean;
}

/** Reads the entries, and lists them as buttons for the device select. */
const createSources = (
  entries: Entry[],
): { select: Device.SelectSource; noneSelected: Device.NoneSelectedSource } => {
  const retrieve: Device.SelectSource["retrieve"] = async (_, key) => {
    const entry = entries.find((e) => e.key === key);
    if (entry == null) throw new Error(`no entry ${key}`);
    return entry;
  };
  return {
    select: {
      typeName: "Modbus server",
      retrieve,
      resourceID: ni.device.resourceID,
      List: ({ visible, onChange }) => (
        <>
          {visible &&
            entries.map((e) => (
              <button key={e.key} onClick={() => onChange(e.key, { clicked: e.key })}>
                {e.name}
              </button>
            ))}
        </>
      ),
    },
    noneSelected: { retrieve, Any: ({ children }) => children(entries.length > 0) },
  };
};

interface RenderNoneSelectedOptions extends Pick<Device.NoneSelectedProps, "connect"> {
  /** The devices that the sources read. */
  entries?: Entry[];
  onConfigure?: Device.NoneSelectedProps["onConfigure"];
  mode?: Form.Mode;
  /** The client that renders the form. The test client when absent. */
  as?: Synnax;
}

const renderNoneSelected = async ({
  entries = [],
  connect,
  onConfigure = vi.fn(),
  mode,
  as = client,
}: RenderNoneSelectedOptions): ReturnType<typeof renderWithDeviceForm> => {
  const sources = createSources(entries);
  return await renderWithDeviceForm(
    <>
      <Device.Select
        icon={<Icon.Device />}
        onConfigure={vi.fn()}
        source={sources.select}
      />
      <Errors.SuspenseBoundary>
        <Device.NoneSelected
          emptyContent="No test devices connected"
          connect={connect}
          source={sources.noneSelected}
          onConfigure={onConfigure}
        />
      </Errors.SuspenseBoundary>
      <FormProbe />
      <CreateGrantProbe resource={connect.resource ?? Device.SCOPE_RESOURCE_ID} />
    </>,
    { deviceKey: "", client: as, mode },
  );
};

const CONFIGURED: Entry = {
  key: "configured",
  name: "Configured",
  rack: 7,
  configured: true,
};
const UNCONFIGURED: Entry = {
  key: "unconfigured",
  name: "Unconfigured",
  rack: 8,
  configured: false,
};

const DEVICE = { key: "dev-key", name: "My Device" };

describe("device empty states", () => {
  describe("NoneSelected", () => {
    it("should offer to connect a device when no device exists", async () => {
      const open = vi.fn(async () => await Promise.resolve(null));
      await renderNoneSelected({ connect: { title: "test hardware", open } });
      await screen.findByText("No test devices connected");
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await waitFor(() => expect(open).toHaveBeenCalledTimes(1));
      expect(screen.getByText("device: rack:none")).toBeTruthy();
    });

    it("should select the device that its connect action resolves with", async () => {
      const open = vi.fn(async () => await Promise.resolve(CONFIGURED.key));
      // The source reads the device that the connect action creates.
      const { noneSelected } = createSources([CONFIGURED]);
      await renderWithDeviceForm(
        <>
          <Device.NoneSelected
            emptyContent="No test devices connected"
            connect={{ title: "test hardware", open }}
            source={{ ...noneSelected, Any: ({ children }) => children(false) }}
            onConfigure={vi.fn()}
          />
          <FormProbe />
        </>,
        { deviceKey: "", client },
      );
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await screen.findByText(`device:${CONFIGURED.key} rack:${CONFIGURED.rack}`);
    });

    it("should configure a connected device that is not configured", async () => {
      const onConfigure = vi.fn();
      const open = vi.fn(async () => await Promise.resolve(UNCONFIGURED.key));
      const { noneSelected } = createSources([UNCONFIGURED]);
      await renderWithDeviceForm(
        <Device.NoneSelected
          emptyContent="No test devices connected"
          connect={{ title: "test hardware", open }}
          source={{ ...noneSelected, Any: ({ children }) => children(false) }}
          onConfigure={onConfigure}
        />,
        { deviceKey: "", client },
      );
      fireEvent.click(await screen.findByText("Connect test hardware"));
      await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(UNCONFIGURED.key));
    });

    it("should open the device select when a device exists", async () => {
      await renderNoneSelected({
        entries: [CONFIGURED],
        connect: { title: "test hardware", open: vi.fn() },
      });
      expect(screen.queryByText(CONFIGURED.name)).toBeNull();
      const message = await screen.findByText("No device selected");
      fireEvent.click(within(message).getByText("Select device"));
      await screen.findByText(CONFIGURED.name);
    });

    it("should not offer to connect a device in a read-only form", async () => {
      await renderNoneSelected({
        connect: { title: "test hardware", open: vi.fn() },
        mode: "preview",
      });
      await screen.findByText("No test devices connected");
      expect(screen.queryByText("Connect test hardware")).toBeNull();
    });

    it("should offer to connect when the client may create the connect resource", async () => {
      await renderNoneSelected({
        connect: {
          title: "test hardware",
          open: vi.fn(),
          resource: channel.TYPE_RESOURCE_ID,
        },
        as: await createTestClientWithGrants(client, {
          create: [channel.TYPE_RESOURCE_ID],
        }),
      });
      expect(await screen.findByText("Connect test hardware")).toBeTruthy();
    });

    it("should not offer to connect when the client may not create the connect resource", async () => {
      await renderNoneSelected({
        connect: {
          title: "test hardware",
          open: vi.fn(),
          resource: channel.TYPE_RESOURCE_ID,
        },
        as: await createTestClientWithGrants(client, {
          create: [Device.SCOPE_RESOURCE_ID],
        }),
      });
      await screen.findByText("No test devices connected");
      await screen.findByText("create granted:false");
      expect(screen.queryByText("Connect test hardware")).toBeNull();
    });

    it("should not offer to select a device in a read-only form", async () => {
      await renderNoneSelected({
        entries: [CONFIGURED],
        connect: { title: "test hardware", open: vi.fn() },
        mode: "preview",
      });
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
