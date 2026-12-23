// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { HTTP } from "@/feature/http";

const SERVER = "3b9d7c1e-2f4a-4e6b-8c0d-5a7f9e1b3c2d";

const ICD = "8c1f2e6a-4b7d-4c3e-9f10-2a5b6c7d8e9f";
const MESSAGE = { message: "1d2e3f4a-5b6c-4d7e-8f90-a1b2c3d4e5f6", bindings: [] };

/** The ICD and request message of a read endpoint that sends one. */
const REQUESTS = { icd: ICD, request: MESSAGE };

/** The ICD and message of a write endpoint that sends one. */
const SENDS = { icd: ICD, message: MESSAGE };

describe("HTTP Task Types", () => {
  describe("READ_SCHEMAS", () => {
    it("should validate the type literal", () => {
      expect(HTTP.Task.READ_SCHEMAS.type.parse(HTTP.Task.READ_TYPE)).toBe(
        HTTP.Task.READ_TYPE,
      );
    });

    it("should keep the request message of an endpoint", () => {
      const config = {
        device: SERVER,
        rate: 1,
        endpoints: [{ key: "ep1", ...REQUESTS }],
      };
      const [endpoint] = HTTP.Task.READ_SCHEMAS.config.parse(config).endpoints;
      expect(endpoint.request).toEqual(MESSAGE);
    });

    it("should reject a non-positive rate", () => {
      const config = {
        device: SERVER,
        rate: 0,
        endpoints: [],
      };
      expect(HTTP.Task.deployReadConfigZ.validate(config)).toBe(false);
    });

    it("should reject a negative rate", () => {
      const config = {
        device: SERVER,
        rate: -1,
        endpoints: [],
      };
      expect(HTTP.Task.deployReadConfigZ.validate(config)).toBe(false);
    });

    it("should validate statusData as field errors", () => {
      HTTP.Task.READ_SCHEMAS.statusData.parse({
        errors: [{ path: "endpoints.0.path", message: "Not found" }],
      });
    });

    it("should validate statusData as null", () => {
      HTTP.Task.READ_SCHEMAS.statusData.parse(null);
    });

    it("should validate statusData as undefined", () => {
      expect(z.validate(HTTP.Task.READ_SCHEMAS.statusData, undefined)).toBe(true);
    });
  });

  describe("read endpoint", () => {
    it("should drop the request and fields of an endpoint from before ICDs", () => {
      const config = {
        device: SERVER,
        rate: 1,
        endpoints: [
          {
            key: "ep1",
            method: "GET",
            path: "/api",
            headers: [{ name: "Accept", value: "application/json" }],
            index: "f1",
            fields: [{ key: "f1", pointer: "/v", channel: 1 }],
          },
        ],
      };
      const [endpoint] = HTTP.Task.READ_SCHEMAS.config.parse(config).endpoints;
      for (const key of ["method", "path", "headers", "fields", "index"])
        expect(endpoint).not.toHaveProperty(key);
    });

    it("should reject an enabled endpoint that sends no request at deploy", () => {
      const result = HTTP.Task.deployReadConfigZ.safeParse({
        device: SERVER,
        rate: 1,
        endpoints: [
          { key: "ep1", ...REQUESTS, messages: [MESSAGE] },
          { key: "ep2", disabled: true },
          { key: "ep3", icd: ICD, messages: [MESSAGE] },
          { key: "ep4", request: MESSAGE, messages: [MESSAGE] },
        ],
      });
      expect(result.error?.issues).toMatchObject([
        { message: "A request is required", path: ["endpoints", 2, "request"] },
        { message: "A request is required", path: ["endpoints", 3, "request"] },
      ]);
    });

    it("should reject an enabled endpoint that reads and writes nothing at deploy", () => {
      const result = HTTP.Task.deployReadConfigZ.safeParse({
        device: SERVER,
        rate: 1,
        endpoints: [
          { key: "ep1", ...REQUESTS },
          { key: "ep2", ...REQUESTS, disabled: true },
          { key: "ep3", ...REQUESTS, messages: [MESSAGE] },
          { key: "ep4", ...REQUESTS, statusChannel: 1 },
          {
            key: "ep5",
            ...REQUESTS,
            responseHeaders: [{ name: "X-Mode", channel: 1 }],
          },
        ],
      });
      expect(result.error?.issues).toEqual([
        expect.objectContaining({
          message: "A message or a response channel is required",
          path: ["endpoints", 0, "messages"],
        }),
      ]);
    });

    it("should reject an endpoint that writes a status code and sends no request at deploy", () => {
      const result = HTTP.Task.deployReadConfigZ.safeParse({
        device: SERVER,
        rate: 1,
        endpoints: [{ key: "ep1", icd: ICD, statusChannel: 1 }],
      });
      expect(result.error?.issues).toMatchObject([
        { message: "A request is required", path: ["endpoints", 0, "request"] },
      ]);
    });
  });

  describe("WRITE_SCHEMAS", () => {
    it("should validate the type literal", () => {
      expect(HTTP.Task.WRITE_SCHEMAS.type.parse(HTTP.Task.WRITE_TYPE)).toBe(
        HTTP.Task.WRITE_TYPE,
      );
    });

    it("should default disabled to false", () => {
      const config = { device: SERVER, endpoints: [{ key: "ep1", ...SENDS }] };
      const result = HTTP.Task.WRITE_SCHEMAS.config.parse(config);
      expect(result.endpoints[0].disabled).toBe(false);
    });

    it("should drop the request of an endpoint from before ICDs", () => {
      const config = {
        device: SERVER,
        endpoints: [
          {
            key: "ep1",
            method: "POST",
            path: "/api",
            idempotent: true,
            queryParams: [{ parameter: "key", value: "abc" }],
            ...SENDS,
          },
        ],
      };
      const [endpoint] = HTTP.Task.WRITE_SCHEMAS.config.parse(config).endpoints;
      for (const key of ["method", "path", "idempotent", "queryParams"])
        expect(endpoint).not.toHaveProperty(key);
      expect(endpoint.message).toEqual(MESSAGE);
    });

    it("should reject an enabled endpoint that sends no message at deploy", () => {
      const result = HTTP.Task.deployWriteConfigZ.safeParse({
        device: SERVER,
        endpoints: [
          { key: "ep1", ...SENDS },
          { key: "ep2", disabled: true },
          { key: "ep3" },
        ],
      });
      expect(result.error?.issues).toMatchObject([
        { message: "A message is required", path: ["endpoints", 2, "message"] },
      ]);
    });
  });
});

describe("draft configs", () => {
  // Drafts persist server-side before configuration, so the shape schema must
  // accept every default config; retrieve parses with it.
  it("should accept the default read config", () => {
    const config = HTTP.Task.READ_SCHEMAS.config.parse({});
    expect(z.validate(HTTP.Task.READ_SCHEMAS.config, config)).toBe(true);
  });
  it("should accept the default write config", () => {
    const config = HTTP.Task.WRITE_SCHEMAS.config.parse({});
    expect(z.validate(HTTP.Task.WRITE_SCHEMAS.config, config)).toBe(true);
  });
});
