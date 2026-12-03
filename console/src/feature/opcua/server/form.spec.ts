// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { CERTIFICATE, createTestClient } from "@synnaxlabs/client/testutil";
import { renderHookSuspended } from "@synnaxlabs/pluto/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const path = deep.path<OPCUA.Server.FormValues>();

describe("OPCUA.Server.useForm", async () => {
  const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
  const wrapper = await createAsyncSynnaxWrapper({ client });

  it("should start a new server with the endpoint scheme", () => {
    const { result } = renderHook(() => OPCUA.Server.useForm({ query: null }), {
      wrapper,
    });
    expect(result.current.form.get(path.connection.endpoint).value).toBe("opc.tcp://");
  });

  it("should create a new server on the first save", async () => {
    const name = uniqueName("opcua_server");
    const { result } = renderHook(() => OPCUA.Server.useForm({ query: null }), {
      wrapper,
    });
    act(() => {
      result.current.form.set(path.name, name);
      result.current.form.set(path.rack, rack.key);
      result.current.form.set(path.connection.endpoint, "opc.tcp://plc:4840");
    });
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const key = result.current.form.get(path.key).value;
    if (key == null) throw new Error("the form did not take the key of the server");
    const stored = await client.opcua.servers.retrieve({ key });
    expect(stored.name).toBe(name);
    expect(stored.connection.endpoint).toBe("opc.tcp://plc:4840");
  });

  it("should keep a server certificate pinned after the form loaded", async () => {
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: {
        endpoint: "opc.tcp://plc:4840",
        security: { mode: "sign", policy: "Basic256Sha256" },
      },
    });
    const { result } = await renderHookSuspended(
      () => OPCUA.Server.useForm({ query: { key: server.key } }),
      { wrapper },
    );
    const cert = await client.certificates.create({
      name: uniqueName("opcua_server_certificate"),
      source: "stored",
      pem: CERTIFICATE.pem,
    });
    await client.opcua.servers.dispatch(
      server.key,
      opcua.server.pin({
        endpoint: "opc.tcp://plc:4840",
        policy: "Basic256Sha256",
        certificate: cert.key,
      }),
    );
    act(() =>
      result.current.form.set(path.connection.endpoint, "opc.tcp://other:4840"),
    );
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const { connection } = await client.opcua.servers.retrieve({ key: server.key });
    expect(connection.endpoint).toBe("opc.tcp://other:4840");
    expect(connection.security).toMatchObject({
      serverTrust: { type: "pinned", certificate: cert.key },
    });
  });

  it("should replace the security when its mode changes", async () => {
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: {
        endpoint: "opc.tcp://plc:4840",
        security: { mode: "sign", policy: "Basic256Sha256" },
      },
    });
    const { result } = await renderHookSuspended(
      () => OPCUA.Server.useForm({ query: { key: server.key } }),
      { wrapper },
    );
    act(() => result.current.form.set(path.connection.security, { mode: "none" }));
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const { connection } = await client.opcua.servers.retrieve({ key: server.key });
    expect(connection.security).toEqual({ mode: "none" });
  });

  it("should remove the password of a login", async () => {
    const password = await client.secrets.create({
      name: uniqueName("opcua_password"),
      source: "stored",
      value: "secret",
    });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: {
        endpoint: "opc.tcp://plc:4840",
        auth: { type: "username", username: "op", password: password.key },
      },
    });
    const { result } = await renderHookSuspended(
      () => OPCUA.Server.useForm({ query: { key: server.key } }),
      { wrapper },
    );
    act(() =>
      result.current.form.set(path.connection.auth, {
        type: "username",
        username: "op",
      }),
    );
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const { connection } = await client.opcua.servers.retrieve({ key: server.key });
    expect(connection.auth).toEqual({ type: "username", username: "op" });
  });
});
