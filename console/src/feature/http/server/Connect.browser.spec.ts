// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterAll, describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { createRunningRack } from "@/platform/device/testutil";
import { pressSaveTrigger, renderModalOpener } from "@/platform/modals/testutil";

const client = createTestClient();

describe("HTTP.Server.useConnectModal", async () => {
  const rack = await createRunningRack(client, "http");
  const createServer = async (
    fields: Partial<http.server.New> = {},
  ): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "api.example.com", port: 8443 },
      ...fields,
    });
  afterAll(async () => {
    await client.http.servers.delete(
      (await client.http.servers.retrieve({ rack: rack.key })).map(({ key }) => key),
    );
  });

  it("should populate the form from an existing server", async () => {
    const server = await createServer({ basePath: "/v2" });
    await renderModalOpener(HTTP.Server.useConnectModal, [{ deviceKey: server.key }], {
      client,
    });
    await screen.findByDisplayValue(server.name);
    expect(screen.getByDisplayValue("api.example.com")).toBeTruthy();
    expect(screen.getByDisplayValue("8443")).toBeTruthy();
    expect(screen.getByDisplayValue("/v2")).toBeTruthy();
  });

  it("should create a server in the typed table", async () => {
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ rack: rack.key }],
      { client },
    );
    fireEvent.change(await screen.findByPlaceholderText("www.example.com"), {
      target: { value: "weather.example.com" },
    });
    pressSaveTrigger();
    const key = await result();
    if (key == null) throw new Error("the modal closed without a server");
    const server = await client.http.servers.retrieve({ key });
    expect(server.rack).toBe(rack.key);
    expect(server.address.host).toBe("weather.example.com");
    expect(server.scheme.type).toBe("https");
    expect(server.auth.type).toBe("none");
  });

  it("should write only the changed fields of an existing server", async () => {
    const server = await createServer();
    const { result } = await renderModalOpener(
      HTTP.Server.useConnectModal,
      [{ deviceKey: server.key }],
      { client },
    );
    const name = uniqueName("renamed");
    fireEvent.change(await screen.findByDisplayValue(server.name), {
      target: { value: name },
    });
    pressSaveTrigger();
    expect(await result()).toBe(server.key);
    const stored = await client.http.servers.retrieve({ key: server.key });
    expect(stored.name).toBe(name);
    expect(stored.address).toEqual(server.address);
  });

  it("should hide certificate validation for plain HTTP", async () => {
    await renderModalOpener(HTTP.Server.useConnectModal, [{}], { client });
    expect(await screen.findByText("Skip certificate validation")).toBeTruthy();
    fireEvent.click(screen.getByText("HTTP"));
    await waitFor(() =>
      expect(screen.queryByText("Skip certificate validation")).toBeNull(),
    );
  });
});
