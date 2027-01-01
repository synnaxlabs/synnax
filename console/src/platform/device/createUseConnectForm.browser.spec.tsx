// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, status } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Flux } from "@synnaxlabs/pluto";
import { deep, sleep } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Device } from "@/platform/device";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { getBySelector } from "@/testutil";

const client = createTestClient();

const schema = z.object({
  key: z.string(),
  name: z.string().min(1, "Name is required"),
  rack: rack.keyZ,
  host: z.string(),
});

type Values = z.infer<typeof schema>;

const PATH = deep.path<Values>();

const NEW: Values = { key: "new", name: "", rack: 0, host: "" };

const STORED = { key: "stored", name: "Stand 3 PLC", host: "10.0.0.1" };

type Test = (client: unknown, values: Values) => Promise<void>;

const REASON = "No route to host";

const failingTest = () => vi.fn<Test>().mockRejectedValue(new Error(REASON));

/** Opens a connect form with the test, for a new device or for the stored one. */
const open = async (test: Test, { stored = false }: { stored?: boolean } = {}) => {
  const { key } = await createRunningRack(client, "http");
  const save = vi.fn<(values: Values) => void>();
  const useForm = Flux.createForm<{ key: string }, typeof schema>({
    name: "device",
    schema,
    initialValues: NEW,
    retrieve: async () => ({ ...STORED, rack: key }),
    update: async ({ value }) => save(value()),
  });
  const useConnectForm = Device.createUseConnectForm({
    useForm,
    integration: "http",
    name: "HTTP",
    initialValues: NEW,
    test,
  });
  const Connect = (props: Device.ConnectProps) => {
    const result = useConnectForm(props);
    return (
      <Device.ConnectForm<typeof schema>
        {...result}
        icon={<Icon.Device />}
        title="Test device"
        namePlaceholder="Device name"
        onCancel={() => props.close()}
      >
        <Form.TextField path={PATH.host} label="Host" />
      </Device.ConnectForm>
    );
  };
  const useConnectModal = Device.createConnectModal(Connect, "http");
  const { result } = await renderModalOpener(
    useConnectModal,
    [stored ? { deviceKey: STORED.key } : { rack: key }],
    { client },
  );
  await screen.findByLabelText("Name");
  if (!stored) {
    type("Name", "Stand 3 PLC");
    type("Host", "10.0.0.1");
  }
  return { save, result, rack: key };
};

const type = (label: string, value: string): void => {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
};

const connect = (): void => {
  fireEvent.click(findButton("Connect"));
};

describe("createUseConnectForm", () => {
  it("should save a device once its test passes", async () => {
    const test = vi.fn<Test>().mockResolvedValue();
    const { save, result, rack } = await open(test);
    connect();
    expect(await result()).toBe("new");
    const values = { key: "new", name: "Stand 3 PLC", rack, host: "10.0.0.1" };
    expect(test).toHaveBeenCalledExactlyOnceWith(expect.anything(), values);
    expect(save).toHaveBeenCalledExactlyOnceWith(values);
  });

  it("should stay open with the reason and save nothing when the test fails", async () => {
    const { save } = await open(failingTest());
    expect(screen.queryByText("Save anyway")).toBeNull();
    connect();
    expect(await screen.findByText(REASON)).toBeTruthy();
    expect(screen.getByDisplayValue("10.0.0.1")).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
  });

  it("should show the message and the reason of the reply of the Driver apart", async () => {
    const reply = { message: "Health check failed", description: "HTTP 404." };
    const error = status.toError({ variant: "error", ...reply });
    await open(vi.fn<Test>().mockRejectedValue(error));
    connect();
    expect(await screen.findByText(reply.message)).toBeTruthy();
    expect(screen.getByText(reply.description)).toBeTruthy();
    expect(screen.queryByText("Failed to connect")).toBeNull();
  });

  it("should head an error that has a status with the message of the status", async () => {
    const message = "You do not have permission to do that";
    const error = Object.assign(new Error("no access to secret"), {
      toStatus: () => ({ message, description: "Ask an administrator." }),
    });
    await open(vi.fn<Test>().mockRejectedValue(error));
    connect();
    expect(await screen.findByText(message)).toBeTruthy();
    expect(screen.queryByText("no access to secret")).toBeNull();
  });

  it("should save with no second test on Save anyway", async () => {
    const test = failingTest();
    const { save, result } = await open(test);
    connect();
    fireEvent.click(await screen.findByText("Save anyway"));
    expect(await result()).toBe("new");
    expect(test).toHaveBeenCalledOnce();
    expect(save).toHaveBeenCalledOnce();
  });

  it("should drop the failure once the connection changes, not the name", async () => {
    await open(failingTest());
    connect();
    await screen.findByText(REASON);
    type("Name", "Stand 4 PLC");
    expect(screen.getByText(REASON)).toBeTruthy();
    type("Host", "10.0.0.2");
    await waitFor(() => expect(screen.queryByText(REASON)).toBeNull());
    expect(screen.queryByText("Save anyway")).toBeNull();
  });

  it("should test again on Connect after a failed test", async () => {
    const test = failingTest();
    const { save, result } = await open(test);
    connect();
    await screen.findByText(REASON);
    test.mockResolvedValue();
    connect();
    expect(await result()).toBe("new");
    expect(test).toHaveBeenCalledTimes(2);
    expect(save).toHaveBeenCalledOnce();
  });

  it("should rename a stored device without a test", async () => {
    const test = failingTest();
    const { save, result } = await open(test, { stored: true });
    type("Name", "Stand 4 PLC");
    fireEvent.click(findButton("Save"));
    expect(await result()).toBe(STORED.key);
    expect(test).not.toHaveBeenCalled();
    expect(save).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ name: "Stand 4 PLC" }),
    );
  });

  it("should say Save only while a press tests nothing", async () => {
    await open(vi.fn<Test>(), { stored: true });
    await screen.findByDisplayValue("Stand 3 PLC");
    findButton("Connect");
    type("Name", "Stand 4 PLC");
    await waitFor(() => findButton("Save"));
    expect(screen.queryByRole("button", { name: /^Connect/ })).toBeNull();
    type("Host", "10.0.0.2");
    await waitFor(() => findButton("Connect"));
    expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
  });

  it("should offer one way to save a stored device renamed after a failed test", async () => {
    await open(failingTest(), { stored: true });
    await screen.findByDisplayValue("Stand 3 PLC");
    connect();
    await screen.findByText("Save anyway");
    type("Name", "Stand 4 PLC");
    await waitFor(() => findButton("Save"));
    expect(screen.queryByText("Save anyway")).toBeNull();
  });

  it.each([
    ["a new device", false, "Connect"],
    ["a stored device", true, "Edit connection"],
  ])("should name the step of %s in the header", async (_, stored, step) => {
    await open(vi.fn<Test>(), { stored });
    const header = getBySelector(document, ".lyra-modal__header");
    expect(header.textContent).toContain(`Device${step}Test device`);
  });

  it("should test a stored device whose name and connection changed", async () => {
    const test = failingTest();
    const { save } = await open(test, { stored: true });
    type("Name", "Stand 4 PLC");
    type("Host", "10.0.0.2");
    connect();
    await screen.findByText(REASON);
    expect(save).not.toHaveBeenCalled();
  });

  it("should test a stored device that the user did not change", async () => {
    const test = failingTest();
    await open(test, { stored: true });
    connect();
    await screen.findByText(REASON);
    expect(test).toHaveBeenCalledOnce();
  });

  it("should save nothing when the connection changes during the test", async () => {
    const { promise, resolve } = Promise.withResolvers<void>();
    const test = vi.fn<Test>(async () => await promise);
    const { save } = await open(test);
    connect();
    await waitFor(() => expect(test).toHaveBeenCalledOnce());
    type("Host", "10.0.0.2");
    resolve();
    expect(await screen.findByText(/^The connection changed/)).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
  });

  it("should save nothing after Cancel during the test", async () => {
    const { promise, resolve } = Promise.withResolvers<void>();
    const test = vi.fn<Test>(async () => await promise);
    const { save, result } = await open(test);
    connect();
    await waitFor(() => expect(test).toHaveBeenCalledOnce());
    fireEvent.click(findButton("Cancel"));
    expect(await result()).toBeNull();
    resolve();
    // Gives a save that nothing stops the time to start.
    await sleep.sleep(1);
    expect(save).not.toHaveBeenCalled();
  });
});
