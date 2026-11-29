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
import { type z } from "zod";

import { opcua } from "@/opcua";
import { reduceAll } from "@/opcua/server/actions";

const server = (
  security: z.input<typeof opcua.server.securityZ>,
): opcua.server.Server =>
  opcua.server.serverZ.parse({
    key: uuid.create(),
    rack: 1,
    name: "PLC",
    connection: { endpoint: "opc.tcp://plc:4840", security },
  });

describe("reduceAll", () => {
  describe("pin", () => {
    const certificate = uuid.create();
    const pin = opcua.server.pin({
      endpoint: "opc.tcp://plc:4840",
      policy: "Basic256Sha256",
      certificate,
    });

    it("should pin the certificate on a secured connection", () => {
      const { next } = reduceAll(server({ mode: "sign", policy: "Basic256Sha256" }), [
        pin,
      ]);
      expect(next.connection.security).toMatchObject({
        mode: "sign",
        serverTrust: { type: "pinned", certificate },
      });
    });

    it("should leave a connection without security as it is", () => {
      const s = server({ mode: "none" });
      expect(reduceAll(s, [pin]).next).toEqual(s);
    });
  });
});
