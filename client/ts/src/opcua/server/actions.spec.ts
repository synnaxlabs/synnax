// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { opcua } from "@/opcua";

const server = (
  security: z.input<typeof opcua.server.securityZ>,
): opcua.server.Server =>
  opcua.server.serverZ.parse({
    key: uuid.create(),
    rack: 1,
    name: "PLC",
    connection: { endpoint: "opc.tcp://plc:4840", security },
  });

describe("opcua.server.reduceAll", () => {
  describe("pin", () => {
    const certificate = uuid.create();
    const pin = opcua.server.pin({
      endpoint: "opc.tcp://plc:4840",
      policy: "Basic256Sha256",
      certificate,
    });

    it("should pin the certificate on a secured connection", () => {
      const { next } = opcua.server.reduceAll(
        server({ mode: "sign", policy: "Basic256Sha256" }),
        [pin],
      );
      expect(next.connection.security).toMatchObject({
        mode: "sign",
        serverTrust: { type: "pinned", certificate, unconfirmed: false },
      });
    });

    it.each([
      {
        name: "confirm an unconfirmed pin",
        stored: true,
        unconfirmed: false,
        want: false,
      },
      { name: "keep a confirmed pin", stored: false, unconfirmed: true, want: false },
      { name: "keep an unconfirmed pin", stored: true, unconfirmed: true, want: true },
    ])("should $name", ({ stored, unconfirmed, want }) => {
      const { next } = opcua.server.reduceAll(
        server({
          mode: "sign",
          policy: "Basic256Sha256",
          serverTrust: { type: "pinned", certificate, unconfirmed: stored },
        }),
        [
          opcua.server.pin({
            endpoint: "opc.tcp://plc:4840",
            policy: "Basic256Sha256",
            certificate,
            unconfirmed,
          }),
        ],
      );
      expect(next.connection.security).toMatchObject({
        serverTrust: { type: "pinned", certificate, unconfirmed: want },
      });
    });

    it("should leave a connection without security as it is", () => {
      const s = server({ mode: "none" });
      expect(opcua.server.reduceAll(s, [pin]).next).toEqual(s);
    });
  });

  describe("trust actions", () => {
    const disable = opcua.server.disableValidation({});
    const reset = opcua.server.resetTrust({});
    const certificate = uuid.create();

    it("should disable validation on a secured connection", () => {
      const { next } = opcua.server.reduceAll(
        server({ mode: "sign", policy: "Basic256Sha256" }),
        [disable],
      );
      expect(next.connection.security).toMatchObject({
        serverTrust: { type: "validation_disabled" },
      });
    });

    it("should reset a pin to first use", () => {
      const { next } = opcua.server.reduceAll(
        server({
          mode: "sign",
          policy: "Basic256Sha256",
          serverTrust: { type: "pinned", certificate },
        }),
        [reset],
      );
      expect(next.connection.security).toMatchObject({
        serverTrust: { type: "first_use" },
      });
    });

    it("should leave a connection without security as it is", () => {
      const s = server({ mode: "none" });
      expect(opcua.server.reduceAll(s, [disable, reset]).next).toEqual(s);
    });
  });

  describe("resolve", () => {
    const parked = (): opcua.server.Server =>
      opcua.server.serverZ.parse({
        key: uuid.create(),
        rack: 1,
        name: "PLC",
        connection: { endpoint: "opc.tcp://plc:4840" },
        unresolved: [
          { kind: "read", key: "6", node: "ns=2;s=A", field: "", channel: 6 },
        ],
      });
    const resolve = (
      from: string,
      endpoint: string = "opc.tcp://plc:4840",
    ): opcua.server.Action =>
      opcua.server.resolve({ key: "6", from, node: "nsu=urn:plc;s=X", endpoint });

    it("should move the binding into the reads with the resolved node", () => {
      const { next } = opcua.server.reduceAll(parked(), [resolve("ns=2;s=A")]);
      expect(next.unresolved).toEqual([]);
      expect(next.reads).toEqual([
        { key: "6", node: "nsu=urn:plc;s=X", field: "", channel: 6 },
      ]);
    });

    it("should keep a binding whose node changed", () => {
      const s = parked();
      expect(opcua.server.reduceAll(s, [resolve("ns=2;s=C")]).next).toEqual(s);
    });

    it("should keep a binding whose server endpoint changed", () => {
      const s = parked();
      const action = resolve("ns=2;s=A", "opc.tcp://moved:4840");
      expect(opcua.server.reduceAll(s, [action]).next).toEqual(s);
    });
  });
});
