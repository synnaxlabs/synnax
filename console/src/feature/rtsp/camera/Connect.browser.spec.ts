// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, rtsp, type secret, type task } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterAll, describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera } from "@/feature/rtsp/testutil";
import { pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const createOnRunningRack = async (
  fields: Partial<rtsp.camera.New> = {},
): Promise<rtsp.camera.Camera> => {
  const rack = await createRunningRack(client, "rtsp");
  return await createCamera(client, rack.key, fields);
};

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: RTSP.Camera.SCANNER.scanType, rack }),
  );

const fill = async (name: string, host: string): Promise<void> => {
  fireEvent.change(await screen.findByPlaceholderText("Camera name"), {
    target: { value: name },
  });
  fireEvent.change(screen.getByLabelText(/^Host/), { target: { value: host } });
};

describe("RTSP.Camera.useConnectModal", () => {
  const cameras: rtsp.camera.Key[] = [];
  const secrets: secret.Key[] = [];
  afterAll(async () => {
    await client.rtsp.cameras.delete(cameras);
    await client.secrets.delete(secrets);
  });

  it("should create a camera with the trimmed host and report it", async () => {
    const rack = await createRunningRack(client, "rtsp");
    const analytics = createTestSink();
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ rack: rack.key }],
      { client, analytics },
    );
    const name = uniqueName("camera");
    await fill(name, " camera.example.com\n");
    expect((await submitAndPass(rack.key)).args).toMatchObject({
      camera: { name, rack: rack.key, address: { host: "camera.example.com" } },
    });
    const key = await result();
    if (key == null) throw new Error("the modal closed without a camera");
    cameras.push(key);
    expect(await client.rtsp.cameras.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address: { host: "camera.example.com" },
      transport: { type: "plaintext" },
      auth: { type: "none" },
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "rtsp",
      }),
    );
  });

  it("should store a username with no password", async () => {
    const rack = await createRunningRack(client, "rtsp");
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    await fill(uniqueName("camera"), "camera.example.com");
    fireEvent.click(screen.getByRole("button", { name: "Username" }));
    fireEvent.change(await screen.findByLabelText(/^Username/, { selector: "input" }), {
      target: { value: "viewer" },
    });
    expect(await findDialogTriggerByText("No secret")).toBeTruthy();
    await submitAndPass(rack.key);
    const key = await result();
    if (key == null) throw new Error("the modal closed without a camera");
    cameras.push(key);
    const { auth } = await client.rtsp.cameras.retrieve({ key });
    expect(auth).toEqual({ type: "username", username: "viewer" });
  });

  it("should write only the changed fields of a stored camera", async () => {
    const password = await createSecret(client, secrets);
    const auth = {
      type: "username",
      username: "viewer",
      password: password.key,
    } as const;
    const camera = await createOnRunningRack({ auth });
    cameras.push(camera.key);
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("127.0.0.1"), {
      target: { value: "10.0.0.7" },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().rtsp.cameras.dispatch(
      camera.key,
      rtsp.camera.set({ path: ["name"], value: renamed }),
    );
    await screen.findByDisplayValue(renamed);
    expect((await submitAndPass(camera.rack)).args).toEqual({
      grant: expect.any(String),
    });
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored).toMatchObject({
      name: renamed,
      address: { host: "10.0.0.7", port: 8554 },
      auth,
    });
  });

  it("should name a new password secret after the camera", async () => {
    const camera = await createOnRunningRack({
      auth: { type: "username", username: "viewer" },
    });
    cameras.push(camera.key);
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ deviceKey: camera.key }], {
      client,
    });
    fireEvent.click(await findDialogTriggerByText("No secret"));
    fireEvent.click(await screen.findByText("Create secret"));
    expect(await screen.findByDisplayValue(`${camera.name} password`)).toBeTruthy();
  });

  it("should save an edited name, transport, and login with no password", async () => {
    const camera = await createOnRunningRack({
      auth: { type: "username", username: "viewer" },
    });
    cameras.push(camera.key);
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    const name = uniqueName("camera");
    fireEvent.change(await screen.findByDisplayValue(camera.name), {
      target: { value: name },
    });
    fireEvent.change(screen.getByDisplayValue("viewer"), {
      target: { value: "operator" },
    });
    fireEvent.click(screen.getByRole("button", { name: "TLS" }));
    await submitAndPass(camera.rack);
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored).toMatchObject({
      name,
      transport: { type: "tls", serverTrust: { type: "system_roots" } },
    });
    expect(stored.auth).toEqual({ type: "username", username: "operator" });
  });

  it("should show that a blank host is required at its input", async () => {
    const rack = await createRunningRack(client, "rtsp");
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await fill(uniqueName("camera"), "   ");
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
  });

  it("should show the port that an empty port takes with each transport", async () => {
    const rack = await createRunningRack(client, "rtsp");
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    expect(await screen.findByPlaceholderText("554")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "TLS" }));
    expect(await screen.findByPlaceholderText("322")).toBeTruthy();
  });

  it("should turn TLS on from a pasted URL and leave out the stream", async () => {
    await renderModalOpener(RTSP.Camera.useConnectModal, [{}], { client });
    await screen.findByPlaceholderText("554");
    pasteHost("rtsps://camera.example.com/stream1");
    await screen.findByPlaceholderText("322");
    screen.getByText("Trust");
    screen.getByText("Left out the path of the URL");
    expect(screen.getByLabelText(/^Host/)).toHaveValue("camera.example.com");
  });
});
