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

describe("HTTP Device types", () => {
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
