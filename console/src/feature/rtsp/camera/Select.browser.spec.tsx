// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { Device } from "@/platform/device";
import { RackProbe, renderWithDeviceForm } from "@/platform/device/testutil";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

const NoneSelected = (): ReactElement => (
  <Device.NoneSelected {...RTSP.Camera.useNoneSelected()} onConfigure={() => {}} />
);
NoneSelected.displayName = "NoneSelected";

const renderSelect = async () =>
  await renderWithDeviceForm(
    <>
      <RTSP.Camera.Select />
      <RackProbe />
    </>,
    { deviceKey: "", client },
  );

// Other specs share the Core, so the first page of the list can leave the camera out.
const search = async (name: string): Promise<void> => {
  fireEvent.click(await findDialogTrigger());
  const field = await screen.findByPlaceholderText("Search RTSP cameras...");
  fireEvent.change(field, { target: { value: name } });
  await waitFor(() => {
    const options = within(screen.getByRole("listbox")).queryAllByRole("option");
    if (options.length === 0 || options.some((o) => !o.textContent?.includes(name)))
      throw new Error(`the search for ${name} has not answered`);
  });
};

describe("RTSP.Camera.Select", async () => {
  const rack = await createRack(client);
  // The first page then holds a camera that no search matches.
  await createCamera(client, rack.key);

  it("should set the rack of the selected camera", async () => {
    const camera = await createCamera(client, rack.key);
    await renderSelect();
    await search(camera.name);
    fireEvent.click(await screen.findByText(camera.name));
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(camera.name);
  });

  it("should show the address of a camera", async () => {
    const camera = await createCamera(client, rack.key);
    await renderSelect();
    await search(camera.name);
    const option = (await screen.findByText(camera.name)).closest("[role=option]");
    if (!(option instanceof HTMLElement)) throw new Error("no option for the camera");
    expect(option.textContent).toContain("127.0.0.1:8554");
    expect(option.textContent).not.toContain("rtsp://");
  });

  it("should badge the selected camera from its connected flag", async () => {
    const camera = await createCamera(client, rack.key);
    await renderSelect();
    await search(camera.name);
    fireEvent.click(await screen.findByText(camera.name));
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Disconnected"),
    );
    await client.statuses.set(
      status.create<typeof rtsp.camera.statusDetailsZ>({
        owner: rtsp.camera.resourceID(camera.key),
        variant: "success",
        message: "Device connected",
        details: { rack: rack.key, camera: camera.key, connected: true },
      }),
    );
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Connected"),
    );
    expect((await findDialogTrigger()).textContent).not.toContain("Disconnected");
  });

  it("should prompt to select a camera when a camera exists", async () => {
    await renderWithDeviceForm(<NoneSelected />, { deviceKey: "", client });
    await screen.findByText("No device selected");
  });
});
