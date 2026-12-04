// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";

describe("HTTP Device Properties", () => {
  describe("propertiesZ", () => {
    it("should validate ZERO_PROPERTIES", () => {
      HTTP.Device.propertiesZ.parse(HTTP.Device.ZERO_PROPERTIES);
    });

    it("should drop the stored health check rows that have no name", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          ...HTTP.Device.ZERO_PROPERTIES.healthCheck,
          headers: [
            { name: "", value: "x" },
            { name: "Accept", value: "json" },
          ],
          queryParams: [{ parameter: "", value: "1" }],
        },
      });
      expect(result.healthCheck.headers).toEqual([{ name: "Accept", value: "json" }]);
      expect(result.healthCheck.queryParams).toEqual([]);
    });

    it("should validate a v1 config with none auth", () => {
      const config: HTTP.Device.Properties = {
        secure: true,
        verifySsl: false,
        timeoutMs: 500,
        maxConcurrentRequests: 6,
        auth: { type: "none" },
        healthCheck: HTTP.Device.ZERO_PROPERTIES.healthCheck,
        write: {},
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.auth.type).toBe("none");
    });

    it("should keep a max response size set by hand", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        maxResponseSize: 1024,
      });
      expect(result.maxResponseSize).toBe(1024);
    });

    it("should validate a v1 config with bearer auth", () => {
      const config: HTTP.Device.Properties = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "bearer", token: "my-token" },
        healthCheck: HTTP.Device.ZERO_PROPERTIES.healthCheck,
        write: {},
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.auth).toEqual({ type: "bearer", token: "my-token" });
    });

    it("should reject bearer auth with empty token", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "bearer", token: "" },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should validate a v1 config with basic auth", () => {
      const config: HTTP.Device.Properties = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "basic", username: "user", password: "pass" },
        healthCheck: HTTP.Device.ZERO_PROPERTIES.healthCheck,
        write: {},
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.auth).toEqual({
        type: "basic",
        username: "user",
        password: "pass",
      });
    });

    it("should reject basic auth with empty username", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "basic", username: "", password: "pass" },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should reject basic auth with empty password", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "basic", username: "user", password: "" },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should validate a v1 config with api_key header auth", () => {
      const config: HTTP.Device.Properties = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: {
          type: "api_key",
          sendAs: "header",
          header: "X-API-Key",
          key: "secret",
        },
        healthCheck: HTTP.Device.ZERO_PROPERTIES.healthCheck,
        write: {},
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.auth).toEqual({
        type: "api_key",
        sendAs: "header",
        header: "X-API-Key",
        key: "secret",
      });
    });

    it("should reject api_key header auth with empty header", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: { type: "api_key", sendAs: "header", header: "", key: "secret" },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should validate a v1 config with api_key query_param auth", () => {
      const config: HTTP.Device.Properties = {
        secure: false,
        verifySsl: false,
        timeoutMs: 200,
        maxConcurrentRequests: 6,
        auth: {
          type: "api_key",
          sendAs: "query_param",
          parameter: "api_key",
          key: "secret",
        },
        healthCheck: HTTP.Device.ZERO_PROPERTIES.healthCheck,
        write: {},
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.auth).toEqual({
        type: "api_key",
        sendAs: "query_param",
        parameter: "api_key",
        key: "secret",
      });
    });

    it("should reject api_key query_param auth with empty parameter", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        maxConcurrentRequests: 6,
        auth: {
          type: "api_key",
          sendAs: "query_param",
          parameter: "",
          key: "secret",
        },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should reject a negative timeout", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: -1,
        auth: { type: "none" },
        read: {},
        version: 1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should default max concurrent requests to 6 when absent", () => {
      const config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        read: {},
        version: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.maxConcurrentRequests).toBe(6);
    });

    it("should keep an explicit max concurrent requests", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: 12,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.maxConcurrentRequests).toBe(12);
    });

    it("should reject zero max concurrent requests", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: 0,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should reject fractional max concurrent requests", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: 2.5,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should reject negative max concurrent requests", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: -1,
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should reject a non-numeric max concurrent requests", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: "6",
      };
      expect(HTTP.Device.propertiesZ.validate(config)).toBe(false);
    });

    it("should accept a max concurrent requests of 1", () => {
      const config = {
        ...HTTP.Device.ZERO_PROPERTIES,
        maxConcurrentRequests: 1,
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.maxConcurrentRequests).toBe(1);
    });

    it("should set max concurrent requests to 6 in ZERO_PROPERTIES", () => {
      expect(HTTP.Device.ZERO_PROPERTIES.maxConcurrentRequests).toBe(6);
    });
  });

  describe("healthCheckZ", () => {
    it("should validate a GET health check without response validation", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "GET",
          path: "/health",
          validateResponse: false,
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.method).toBe("GET");
      expect(result.healthCheck.validateResponse).toBe(false);
    });

    it("should validate a GET health check with response validation", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "GET",
          path: "/health",
          validateResponse: true,
          response: {
            pointer: "/status",
            expectedValueType: "string",
            expectedValue: "ok",
          },
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.validateResponse).toBe(true);
    });

    it("should validate a POST health check without response validation", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "POST",
          path: "/health",
          body: '{"check": true}',
          validateResponse: false,
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.method).toBe("POST");
      expect(result.healthCheck.validateResponse).toBe(false);
    });

    it("should validate a POST health check with response validation", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "POST",
          path: "/health",
          body: '{"check": true}',
          validateResponse: true,
          response: {
            pointer: "/alive",
            expectedValueType: "boolean",
            expectedValue: true,
          },
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.method).toBe("POST");
      expect(result.healthCheck.validateResponse).toBe(true);
    });

    it("should validate a POST health check without body", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "POST",
          path: "/health",
          validateResponse: false,
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.method).toBe("POST");
    });

    it("should validate health check with headers and query params", () => {
      const config: HTTP.Device.Properties = {
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "GET",
          path: "/health",
          headers: [{ name: "Authorization", value: "Bearer token" }],
          queryParams: [{ parameter: "verbose", value: "true" }],
          validateResponse: false,
        },
      };
      const result = HTTP.Device.propertiesZ.parse(config);
      expect(result.healthCheck.path).toBe("/health");
    });

    it("should drop a stored health check header with an empty name", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "GET",
          path: "/health",
          headers: [
            { name: "X-Key", value: "" },
            { name: "", value: "abc" },
          ],
          validateResponse: false,
        },
      });
      expect(result.healthCheck.headers).toEqual([{ name: "X-Key", value: "" }]);
    });

    it("should reject validateResponse true without response field", () => {
      const result = HTTP.Device.healthCheckZ.safeParse({
        method: "GET",
        path: "/health",
        validateResponse: true,
      });
      expect(result.success).toBe(false);
    });

    it("should reject validateResponse true with invalid pointer", () => {
      const result = HTTP.Device.healthCheckZ.safeParse({
        method: "GET",
        path: "/health",
        validateResponse: true,
        response: {
          pointer: "no-leading-slash",
          value: { expectedValueType: "string", expectedValue: "ok" },
        },
      });
      expect(result.success).toBe(false);
    });

    it("should reject validateResponse true with an empty pointer", () => {
      const result = HTTP.Device.healthCheckZ.safeParse({
        method: "GET",
        path: "/health",
        validateResponse: true,
        response: { pointer: "", expectedValueType: "string", expectedValue: "ok" },
      });
      expect(result.success).toBe(false);
    });

    it("should default a missing validateResponse to false without a response", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: { method: "GET", path: "/health" },
      });
      expect(result.healthCheck.validateResponse).toBe(false);
    });

    it("should default a missing validateResponse to true with a response", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: {
          method: "GET",
          path: "/health",
          response: {
            pointer: "/status",
            expectedValueType: "string",
            expectedValue: "ok",
          },
        },
      });
      expect(result.healthCheck.validateResponse).toBe(true);
      if (result.healthCheck.validateResponse)
        expect(result.healthCheck.response.pointer).toBe("/status");
    });

    it("should keep an explicit validateResponse over the default", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        healthCheck: { method: "POST", path: "/health", validateResponse: false },
      });
      expect(result.healthCheck.validateResponse).toBe(false);
    });

    it("should default a v1 config with no health check to the zero health check", () => {
      const { healthCheck: _, ...rest } = HTTP.Device.ZERO_PROPERTIES;
      const result = HTTP.Device.propertiesZ.parse(rest);
      expect(result.healthCheck).toEqual(HTTP.Device.ZERO_PROPERTIES.healthCheck);
    });
  });

  describe("read endpoint properties", () => {
    it("should keep a numeric index", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        read: { "/data": { index: 42, channels: { "/temperature": 7 } } },
      });
      expect(result.read["/data"].index).toBe(42);
    });

    it("should read a null index as zero", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        read: { "/data": { index: null, channels: { "/temperature": 7 } } },
      });
      expect(result.read["/data"].index).toBe(0);
      expect(result.read["/data"].channels).toEqual({ "/temperature": 7 });
    });

    it("should read a field uuid index as zero", () => {
      const result = HTTP.Device.propertiesZ.parse({
        ...HTTP.Device.ZERO_PROPERTIES,
        read: {
          "/data": {
            index: "1f3c1c1e-3f1a-4d2b-9c8e-0d8a1d2e3f4a",
            channels: {},
          },
        },
      });
      expect(result.read["/data"].index).toBe(0);
    });
  });

  describe("v0 migration", () => {
    it("should migrate v0 none auth to v1", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({ type: "none" });
      expect(result.maxConcurrentRequests).toBe(6);
    });

    it("should migrate v0 bearer auth to v1", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "bearer", token: "my-token" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({ type: "bearer", token: "my-token" });
    });

    it("should migrate v0 basic auth to v1", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "basic", username: "user", password: "pass" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({
        type: "basic",
        username: "user",
        password: "pass",
      });
    });

    it("should migrate v0 api_key auth to v1 header auth", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "api_key", header: "X-API-Key", key: "secret" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({
        type: "api_key",
        sendAs: "header",
        header: "X-API-Key",
        key: "secret",
      });
    });

    it("should migrate v0 none auth with queryParams to v1 api_key query_param auth", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        queryParams: { api_key: "secret" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({
        type: "api_key",
        sendAs: "query_param",
        parameter: "api_key",
        key: "secret",
      });
    });

    it("should migrate v0 none auth with empty queryParams to v1 none auth", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        queryParams: {},
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.version).toBe(1);
      expect(result.auth).toEqual({ type: "none" });
    });

    it("should strip headers from v0 config", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        headers: { "Content-Type": "application/json" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result).not.toHaveProperty("headers");
    });

    it("should apply defaults for omitted v0 fields", () => {
      const v0Config = {
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.secure).toBe(true);
      expect(result.verifySsl).toBe(true);
      expect(result.timeoutMs).toBeGreaterThan(0);
    });

    it("should migrate v0 to a health check without response validation", () => {
      const v0Config = {
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.healthCheck).toEqual(HTTP.Device.ZERO_PROPERTIES.healthCheck);
      expect(result.write).toEqual({});
    });

    it("should migrate v0 readIndexes to v1 read", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        readIndexes: { "/api/data": 42, "/api/status": 99 },
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.read).toEqual({
        "/api/data": { index: 42, channels: {} },
        "/api/status": { index: 99, channels: {} },
      });
      expect(result).not.toHaveProperty("readIndexes");
    });

    it("should migrate v0 empty readIndexes to v1 empty read", () => {
      const v0Config = {
        secure: true,
        verifySsl: true,
        timeoutMs: 100,
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.read).toEqual({});
    });

    it("should set write to empty object on migration", () => {
      const v0Config = {
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.write).toEqual({});
    });

    it("should set healthCheck to the zero health check on migration", () => {
      const v0Config = {
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.healthCheck).toEqual(HTTP.Device.ZERO_PROPERTIES.healthCheck);
    });

    it("should set max concurrent requests to 6 on migration", () => {
      const v0Config = {
        auth: { type: "none" },
        readIndexes: {},
      };
      const result = HTTP.Device.propertiesZ.parse(v0Config);
      expect(result.maxConcurrentRequests).toBe(6);
    });
  });

  describe("header entries", () => {
    it("should validate a valid header entry", () => {
      const result = HTTP.Device.headersZ.safeParse([
        { name: "Accept", value: "text/html" },
      ]);
      expect(result.success).toBe(true);
    });

    it("should reject a header with no name", () => {
      expect(HTTP.Device.headersZ.safeParse([{ value: "text/html" }]).success).toBe(
        false,
      );
    });

    it("should default a missing header value to empty", () => {
      const result = HTTP.Device.headersZ.parse([{ name: "Accept" }]);
      expect(result).toEqual([{ name: "Accept", value: "" }]);
    });
  });

  describe("query param entries", () => {
    it("should validate a valid query param entry", () => {
      const result = HTTP.Device.queryParamsZ.safeParse([
        { parameter: "limit", value: "10" },
      ]);
      expect(result.success).toBe(true);
    });

    it("should reject a query parameter with no name", () => {
      expect(HTTP.Device.queryParamsZ.safeParse([{ value: "10" }]).success).toBe(false);
    });

    it("should default a missing value to empty", () => {
      const result = HTTP.Device.queryParamsZ.parse([{ parameter: "limit" }]);
      expect(result).toEqual([{ parameter: "limit", value: "" }]);
    });
  });

  describe("headersZ", () => {
    it("should validate a v1 header array", () => {
      const result = HTTP.Device.headersZ.parse([
        { name: "Accept", value: "application/json" },
      ]);
      expect(result).toEqual([{ name: "Accept", value: "application/json" }]);
    });

    it("should not migrate a v0 header record", () => {
      // The Core migrates stored configs; the console only speaks list shapes.
      const result = HTTP.Device.headersZ.safeParse({
        Accept: "application/json",
        "X-Key": "val",
      });
      expect(result.success).toBe(false);
    });

    it("should reject duplicate header names", () => {
      const result = HTTP.Device.headersZ.safeParse([
        { name: "Accept", value: "text/plain" },
        { name: "Accept", value: "application/json" },
      ]);
      expect(result.error?.issues).toMatchObject([
        { message: 'Duplicate header "Accept"', path: [1, "name"] },
      ]);
    });

    it("should accept an empty array", () => {
      const result = HTTP.Device.headersZ.parse([]);
      expect(result).toEqual([]);
    });

    it("should reject an empty header name", () => {
      const result = HTTP.Device.headersZ.safeParse([{ name: "", value: "a" }]);
      expect(result.success).toBe(false);
    });

    it("should report only the required name of each blank header", () => {
      const result = HTTP.Device.headersZ.safeParse([
        { name: "", value: "a" },
        { name: "", value: "b" },
      ]);
      expect(result.error?.issues).toMatchObject([
        { message: "Name is required", path: [0, "name"] },
        { message: "Name is required", path: [1, "name"] },
      ]);
    });
  });

  describe("queryParamsZ", () => {
    it("should validate a v1 query param array", () => {
      const result = HTTP.Device.queryParamsZ.parse([
        { parameter: "limit", value: "10" },
      ]);
      expect(result).toEqual([{ parameter: "limit", value: "10" }]);
    });

    it("should not migrate a v0 query param record", () => {
      expect(HTTP.Device.queryParamsZ.validate({ limit: "10", offset: "20" })).toBe(
        false,
      );
    });

    it("should reject duplicate parameter names", () => {
      const result = HTTP.Device.queryParamsZ.safeParse([
        { parameter: "limit", value: "10" },
        { parameter: "limit", value: "20" },
      ]);
      expect(result.error?.issues).toMatchObject([
        { message: 'Duplicate query parameter "limit"', path: [1, "parameter"] },
      ]);
    });

    it("should accept an empty array", () => {
      const result = HTTP.Device.queryParamsZ.parse([]);
      expect(result).toEqual([]);
    });

    it("should reject an empty parameter name", () => {
      const result = HTTP.Device.queryParamsZ.safeParse([
        { parameter: "", value: "a" },
      ]);
      expect(result.success).toBe(false);
    });

    it("should report only the required name of each blank parameter", () => {
      const result = HTTP.Device.queryParamsZ.safeParse([
        { parameter: "", value: "a" },
        { parameter: "", value: "b" },
      ]);
      expect(result.error?.issues).toMatchObject([
        { message: "Parameter is required", path: [0, "parameter"] },
        { message: "Parameter is required", path: [1, "parameter"] },
      ]);
    });
  });
});
