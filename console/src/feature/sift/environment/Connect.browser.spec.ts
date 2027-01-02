// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, sift, type task } from "@synnaxlabs/client";
import { createRunningRack, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createAPIKey, createEnvironment } from "@/feature/sift/testutil";
import { pasteHost } from "@/platform/address/testutil";
import { createTestSink } from "@/platform/analytics/testutil";
import { createScanTask, submitAndPassTest } from "@/platform/device/testutil";
import { pressSubmit, renderModalOpener } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { selectFromDropdown } from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

// The modal saves only on a rack with a running Driver, and a heartbeat lasts one test.
const createRack = async () => await createRunningRack(client, "sift");

/** Submits the form, then passes its connection test on the rack. */
const submitAndPass = async (rack: rack.Key): Promise<task.Command> =>
  await submitAndPassTest(
    client,
    await createScanTask(client, { type: sift.SCAN_TYPE, rack }),
  );

describe("Sift.Environment.useConnectModal", () => {
  it("should populate the form from an existing environment", async () => {
    const rack = await createRack();
    const env = await createEnvironment(client, rack.key);
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      {
        client,
      },
    );
    await screen.findByDisplayValue(env.name);
    expect(screen.getByDisplayValue(env.address.host)).toBeTruthy();
  });

  it("should require a host and an API key", async () => {
    const rack = await createRack();
    await renderModalOpener(Sift.Environment.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    await screen.findByRole("dialog");
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
    expect(screen.getByText("API key is required")).toBeTruthy();
  });

  it("should create an environment", async () => {
    const rack = await createRack();
    const apiKey = await createAPIKey(client);
    const name = uniqueName("sift_env");
    await renderModalOpener(Sift.Environment.useConnectModal, [{ rack: rack.key }], {
      client,
    });
    fireEvent.change(await screen.findByPlaceholderText("Environment name"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "sift.example.com" },
    });
    fireEvent.click(await findDialogTriggerByText("Select a secret"));
    fireEvent.click(await findOption("secret", apiKey.name));
    expect((await submitAndPass(rack.key)).args).toEqual({ grant: expect.any(String) });
    await waitFor(async () => {
      const [env] = await client.sift.environments.retrieve({
        where: { name: { eq: name } },
      });
      expect(env).toMatchObject({
        rack: rack.key,
        address: { host: "sift.example.com" },
        apiKey: apiKey.key,
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
      });
    });
  });

  it("should report an environment it connected", async () => {
    const rack = await createRack();
    const apiKey = await createAPIKey(client);
    const analytics = createTestSink();
    await renderModalOpener(Sift.Environment.useConnectModal, [{ rack: rack.key }], {
      client,
      analytics,
    });
    fireEvent.change(await screen.findByPlaceholderText("Environment name"), {
      target: { value: uniqueName("sift_env") },
    });
    fireEvent.change(screen.getByLabelText(/^Host/), {
      target: { value: "sift.example.com" },
    });
    fireEvent.click(await findDialogTriggerByText("Select a secret"));
    fireEvent.click(await findOption("secret", apiKey.name));
    await submitAndPass(rack.key);
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_connected", {
        integration: "sift",
      }),
    );
  });

  it("should not report an edit as a new connection", async () => {
    const rack = await createRack();
    const env = await createEnvironment(client, rack.key);
    const analytics = createTestSink();
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      { client, analytics },
    );
    const renamed = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(env.name), {
      target: { value: renamed },
    });
    pressSubmit();
    await waitFor(async () =>
      expect(await client.sift.environments.retrieve({ key: env.key })).toMatchObject({
        name: renamed,
      }),
    );
    expect(analytics.capture).not.toHaveBeenCalled();
  });

  it("should save an edit and keep the fields it did not change", async () => {
    const rack = await createRack();
    const env = await createEnvironment(client, rack.key);
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      {
        client,
      },
    );
    const renamed = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(env.name), {
      target: { value: renamed },
    });
    pressSubmit();
    await waitFor(async () =>
      expect(await client.sift.environments.retrieve({ key: env.key })).toMatchObject({
        name: renamed,
        address: env.address,
        apiKey: env.apiKey,
      }),
    );
  });

  it("should switch an edit to plaintext and keep the other fields", async () => {
    const rack = await createRack();
    const env = await createEnvironment(client, rack.key);
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      {
        client,
      },
    );
    await screen.findByDisplayValue(env.name);
    fireEvent.click(screen.getByRole("button", { name: "None" }));
    await submitAndPass(rack.key);
    await waitFor(async () =>
      expect(await client.sift.environments.retrieve({ key: env.key })).toMatchObject({
        name: env.name,
        address: env.address,
        apiKey: env.apiKey,
        transport: { type: "plaintext" },
      }),
    );
  });

  it("should save a change to the TLS server trust", async () => {
    const rack = await createRack();
    const env = await createEnvironment(client, rack.key);
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      {
        client,
      },
    );
    await screen.findByDisplayValue(env.name);
    await selectFromDropdown("System roots", "Any server");
    await submitAndPass(rack.key);
    await waitFor(async () =>
      expect(await client.sift.environments.retrieve({ key: env.key })).toMatchObject({
        name: env.name,
        transport: { type: "tls", serverTrust: { type: "validation_disabled" } },
      }),
    );
  });

  it("should move an environment to another rack", async () => {
    const rack = await createRack();
    const other = await createRack();
    const env = await createEnvironment(client, rack.key);
    await renderModalOpener(
      Sift.Environment.useConnectModal,
      [{ deviceKey: env.key }],
      {
        client,
      },
    );
    await screen.findByDisplayValue(env.name);
    fireEvent.click(await findDialogTriggerByText(rack.name));
    fireEvent.click(await findOption("Driver", other.name));
    await submitAndPass(other.key);
    await waitFor(async () =>
      expect(await client.sift.environments.retrieve({ key: env.key })).toMatchObject({
        rack: other.key,
        name: env.name,
        address: env.address,
        apiKey: env.apiKey,
      }),
    );
  });

  it.each(["http://sift.example.com:80", "http://sift.example.com"])(
    "should show port 80 for the pasted %s, since an empty port is 443",
    async (url) => {
      await renderModalOpener(Sift.Environment.useConnectModal, [{}], { client });
      await screen.findByText("Trust");
      pasteHost(url);
      await waitFor(() => expect(screen.queryByText("Trust")).toBeNull());
      expect(screen.getByLabelText(/^Host/)).toHaveValue("sift.example.com");
      expect(screen.getByLabelText(/^Port/)).toHaveValue("80");
    },
  );
});
