// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp, type secret, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, describe, expect, it, vi } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera } from "@/feature/rtsp/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { createSecret } from "@/platform/secret/testutil";
import { selectFromDropdown } from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const createOnRunningRack = async (
  fields: Partial<rtsp.camera.New> = {},
): Promise<rtsp.camera.Camera> => {
  const rack = await createRunningRack(client, "rtsp");
  return await createCamera(client, rack.key, fields);
};

const createReader = async (
  device: rtsp.camera.Key,
  path: string,
): Promise<task.Task> =>
  await client.tasks.create({
    name: uniqueName("reader"),
    type: RTSP.Task.READ_TYPE,
    config: RTSP.Task.READ_SCHEMAS.config.parse({ device, path }),
  });

/** Creates a camera that binds a stream at each path. */
const createWithStreams = async (paths: string[]): Promise<rtsp.camera.Camera> => {
  const channels = await client.channels.create(
    paths.map(() => ({ name: uniqueName("video"), dataType: "video", virtual: true })),
  );
  return await createOnRunningRack({
    reads: channels.map(({ key }, i) => ({
      key: `${i}`,
      path: paths[i],
      channel: key,
    })),
  });
};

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
    pressSubmit();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a camera");
    cameras.push(key);
    expect(await client.rtsp.cameras.retrieve({ key })).toMatchObject({
      name,
      rack: rack.key,
      address: { host: "camera.example.com" },
      transport: { type: "plaintext" },
      auth: { type: "none" },
      reads: [],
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
    await selectFromDropdown("None", "Username");
    fireEvent.change(await screen.findByLabelText(/^Username/, { selector: "input" }), {
      target: { value: "viewer" },
    });
    expect(await findDialogTriggerByText("No secret")).toBeTruthy();
    pressSubmit();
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
    pressSubmit();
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
    fireEvent.click(await screen.findByText("New secret"));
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
    await selectFromDropdown("Plaintext", "TLS");
    pressSubmit();
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored).toMatchObject({
      name,
      transport: { type: "tls", serverTrust: { type: "system_roots" } },
    });
    expect(stored.auth).toEqual({ type: "username", username: "operator" });
  });

  it("should keep the streams that the camera binds", async () => {
    const channel = await client.channels.create({
      name: uniqueName("video"),
      dataType: "video",
      virtual: true,
    });
    const reads = [{ key: "main", path: "/live", channel: channel.key }];
    const camera = await createOnRunningRack({ reads });
    cameras.push(camera.key);
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    fireEvent.change(await screen.findByDisplayValue("8554"), {
      target: { value: "554" },
    });
    pressSubmit();
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored.reads).toEqual(reads);
  });

  it("should remove a stream, so its channel can be deleted", async () => {
    const [kept, dropped] = await client.channels.create(
      ["video", "video"].map((name) => ({
        name: uniqueName(name),
        dataType: "video",
        virtual: true,
      })),
    );
    const camera = await createOnRunningRack({
      reads: [
        { key: "main", path: "/live", channel: kept.key },
        { key: "old", path: "/old", channel: dropped.key },
      ],
    });
    cameras.push(camera.key);
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    expect(await screen.findByText(dropped.name)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove stream /old" }));
    await waitFor(() => expect(screen.queryByText("/old")).toBeNull());
    expect(screen.getByText("/live")).toBeTruthy();
    pressSubmit();
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored.reads).toEqual([{ key: "main", path: "/live", channel: kept.key }]);
    await client.channels.delete(dropped.key);
  });

  it("should keep a stream that another client adds while the form is open", async () => {
    const [dropped, added] = await client.channels.create(
      ["video", "video"].map((name) => ({
        name: uniqueName(name),
        dataType: "video",
        virtual: true,
      })),
    );
    const camera = await createOnRunningRack({
      reads: [{ key: "old", path: "/old", channel: dropped.key }],
    });
    cameras.push(camera.key);
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Remove stream /old" }));
    await waitFor(() => expect(screen.queryByText("/old")).toBeNull());
    const read = { key: "new", path: "/new", channel: added.key };
    await createTestClient().rtsp.cameras.dispatch(
      camera.key,
      rtsp.camera.insert({ path: ["reads"], value: read }),
    );
    expect(await screen.findByText("/new")).toBeTruthy();
    expect(screen.queryByText("/old")).toBeNull();
    pressSubmit();
    expect(await result()).toBe(camera.key);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored.reads).toEqual([read]);
  });

  it("should ask before it removes a stream that a task reads", async () => {
    const channels = await client.channels.create(
      ["read", "unread"].map((name) => ({
        name: uniqueName(name),
        dataType: "video",
        virtual: true,
      })),
    );
    const camera = await createOnRunningRack({
      reads: channels.map(({ key }, i) => ({
        key: `${i}`,
        path: `/${i}`,
        channel: key,
      })),
    });
    cameras.push(camera.key);
    const reader = await createReader(camera.key, "/0");
    const { result } = await renderModalOpener(
      RTSP.Camera.useConnectModal,
      [{ deviceKey: camera.key }],
      { client },
    );
    const find = async (path: string) =>
      await screen.findByRole("button", { name: `Remove stream ${path}` });
    fireEvent.click(await find("/0"));
    expect(
      await screen.findByText(
        `${reader.name} reads this stream. The next start fails unless it is a deploy from the task form, which creates a new channel. Plots and views of the old channel then get no more data.`,
      ),
    ).toBeTruthy();
    const dialogs = screen.getAllByRole("dialog");
    fireEvent.click(
      within(dialogs[dialogs.length - 1]).getByRole("button", { name: /^Cancel/ }),
    );
    await waitFor(() => expect(screen.queryByText("Remove the stream /0?")).toBeNull());
    fireEvent.click(await find("/0"));
    fireEvent.click(await screen.findByRole("button", { name: /^Remove(?! stream)/ }));
    await waitFor(() => expect(screen.queryByText("/0")).toBeNull());
    await waitFor(async () => expect(document.activeElement).toBe(await find("/1")));
    pressSubmit();
    expect(await result()).toBe(camera.key);
    const { reads } = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(reads.map(({ path }) => path)).toEqual(["/1"]);
    // The Core keeps a camera that a task uses.
    await client.tasks.delete(reader.key);
  });

  it("should name each task that reads the stream", async () => {
    const camera = await createWithStreams(["/0"]);
    cameras.push(camera.key);
    const readers = [
      await createReader(camera.key, "/0"),
      await createReader(camera.key, "/0"),
    ];
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ deviceKey: camera.key }], {
      client,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Remove stream /0" }));
    const description = await screen.findByText(/ and .* read this stream\./);
    for (const { name } of readers) expect(description.textContent).toContain(name);
    await client.tasks.delete(readers.map(({ key }) => key));
  });

  it("should not ask for a task on another stream or another camera", async () => {
    const camera = await createWithStreams(["/0", "/1"]);
    const other = await createWithStreams(["/1"]);
    cameras.push(camera.key, other.key);
    const readers = [
      await createReader(camera.key, "/0"),
      await createReader(other.key, "/1"),
    ];
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ deviceKey: camera.key }], {
      client,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Remove stream /1" }));
    await waitFor(() => expect(screen.queryByText("/1")).toBeNull());
    expect(screen.getByText("/0")).toBeTruthy();
    await client.tasks.delete(readers.map(({ key }) => key));
  });

  describe("while the tasks load", () => {
    /** Opens the form of a camera with a stream that a task reads. Holds one load. */
    const openHeld = async () => {
      const camera = await createWithStreams(["/0"]);
      cameras.push(camera.key);
      const reader = await createReader(camera.key, "/0");
      const held = createTestClient();
      const gate = Promise.withResolvers<void>();
      const retrieve = held.tasks.retrieve.bind(held.tasks);
      const load = vi
        .spyOn(held.tasks, "retrieve")
        .mockImplementationOnce(async (...args: Parameters<typeof retrieve>) => {
          await gate.promise;
          return await retrieve(...args);
        });
      const { result } = await renderModalOpener(
        RTSP.Camera.useConnectModal,
        [{ deviceKey: camera.key }],
        { client: held },
      );
      const button = await screen.findByRole("button", { name: "Remove stream /0" });
      return { reader, gate, load, result, button };
    };

    it("should ask once for two clicks", async () => {
      const { reader, gate, load, button } = await openHeld();
      fireEvent.click(button);
      await waitFor(() => expect(button.getAttribute("aria-disabled")).toBe("true"));
      fireEvent.click(button);
      gate.resolve();
      expect(await screen.findByText("Remove the stream /0?")).toBeTruthy();
      expect(load).toHaveBeenCalledOnce();
      await client.tasks.delete(reader.key);
    });

    it("should not ask once the form closes", async () => {
      const { reader, gate, load, result, button } = await openHeld();
      fireEvent.click(button);
      fireEvent.click(screen.getByRole("button", { name: /^Cancel/ }));
      expect(await result()).toBeNull();
      gate.resolve();
      await load.mock.results[0].value;
      await expect(
        screen.findByText("Remove the stream /0?", {}, { timeout: 200 }),
      ).rejects.toThrow("Unable to find");
      await client.tasks.delete(reader.key);
    });

    it("should keep the stream when the load fails, and allow a retry", async () => {
      const { reader, gate, button } = await openHeld();
      fireEvent.click(button);
      await waitFor(() => expect(button.getAttribute("aria-disabled")).toBe("true"));
      gate.reject(new Error("the load failed"));
      await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
      expect(screen.getByText("/0")).toBeTruthy();
      fireEvent.click(button);
      expect(await screen.findByText("Remove the stream /0?")).toBeTruthy();
      await client.tasks.delete(reader.key);
    });
  });

  it("should keep the focus in the form as streams are removed", async () => {
    const channels = await client.channels.create(
      ["a", "b", "c"].map((name) => ({
        name: uniqueName(name),
        dataType: "video",
        virtual: true,
      })),
    );
    const camera = await createOnRunningRack({
      reads: channels.map(({ key }, i) => ({
        key: `${i}`,
        path: `/${i}`,
        channel: key,
      })),
    });
    cameras.push(camera.key);
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ deviceKey: camera.key }], {
      client,
    });
    const find = async (path: string) =>
      await screen.findByRole("button", { name: `Remove stream ${path}` });
    fireEvent.click(await find("/1"));
    await waitFor(() => expect(screen.queryByText("/1")).toBeNull());
    expect(document.activeElement).toBe(await find("/2"));
    fireEvent.click(await find("/2"));
    await waitFor(() => expect(screen.queryByText("/2")).toBeNull());
    expect(document.activeElement).toBe(await find("/0"));
    fireEvent.click(await find("/0"));
    await waitFor(() => expect(screen.queryByText("Streams")).toBeNull());
    expect(document.activeElement).toBe(screen.getByRole("dialog"));
  });

  it("should keep the remove button of a long stream inside the form", async () => {
    const long = await client.channels.create({
      name: uniqueName("video".repeat(30)),
      dataType: "video",
      virtual: true,
    });
    const path = `/${"stream/".repeat(40)}`;
    const camera = await createOnRunningRack({
      reads: [{ key: "long", path, channel: long.key }],
    });
    cameras.push(camera.key);
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ deviceKey: camera.key }], {
      client,
    });
    const name = await screen.findByText(long.name);
    const right = (el: HTMLElement) => el.getBoundingClientRect().right;
    const button = screen.getByRole("button", { name: `Remove stream ${path}` });
    expect(right(button)).toBeLessThan(right(screen.getByRole("dialog")));
    expect(right(name)).toBeLessThan(right(button));
    expect(name.clientWidth).toBeGreaterThan(0);
    expect(button.scrollWidth).toBeLessThanOrEqual(button.clientWidth);
  });

  it("should show no streams for a new camera", async () => {
    const rack = await createRunningRack(client, "rtsp");
    await renderModalOpener(RTSP.Camera.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    expect(await screen.findByText("Security")).toBeTruthy();
    expect(screen.queryByText("Streams")).toBeNull();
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
    await selectFromDropdown("Plaintext", "TLS");
    expect(await screen.findByPlaceholderText("322")).toBeTruthy();
  });
});
