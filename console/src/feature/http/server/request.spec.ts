// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";

const parameter = (
  name: string,
  location: icd.HTTPParameterLocation,
  fallback?: string,
): icd.HTTPParameter => icd.httpParameterZ.parse({ name, location, default: fallback });

const value = (field: string, text: string): icd.WriteBinding => ({
  type: "value",
  field,
  value: { type: "string", value: text },
});

describe("HTTP.Server request", () => {
  describe("requestOf", () => {
    it("should send a GET request with an empty path for no HTTP request", () => {
      expect(HTTP.Server.requestOf(undefined)).toEqual({
        method: "GET",
        path: "",
        query: [],
      });
      expect(HTTP.Server.requestOf({ http: undefined })).toEqual({
        method: "GET",
        path: "",
        query: [],
      });
    });

    it("should fill each path parameter and send each query parameter in order", () => {
      const id = parameter("id", "path");
      const page = parameter("page", "query", "1");
      const sort = parameter("sort", "query");
      const sent = icd.httpRequestZ.parse({
        method: "POST",
        path: "/items/{id}/{id}",
        parameters: [sort, id, page],
      });
      expect(
        HTTP.Server.requestOf({ http: sent }, [
          value(id.key, "7"),
          value(sort.key, ""),
        ]),
      ).toEqual({
        method: "POST",
        path: "/items/7/7",
        query: [
          { parameter: "sort", value: "" },
          { parameter: "page", value: "1" },
        ],
      });
    });

    it("should fill each path parameter as one segment, as the Driver encodes it", () => {
      const unit = parameter("unit", "path");
      const sent = icd.httpRequestZ.parse({
        path: "/units/{unit}/status{other}",
        parameters: [unit],
      });
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(unit.key, "pump 1/a%")]).path,
      ).toBe("/units/pump%201%2Fa%25/status{other}");
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(unit.key, "-._~!$&'()*+,;=:@é")])
          .path,
      ).toBe("/units/-._~!$&'()*+,;=:@%C3%A9/status{other}");
    });

    it("should leave out parameters with no value and headers", () => {
      const sent = icd.httpRequestZ.parse({
        path: "/items/{id}",
        parameters: [
          parameter("id", "path"),
          parameter("page", "query"),
          parameter("Accept", "header", "text/plain"),
        ],
      });
      expect(HTTP.Server.requestOf({ http: sent })).toEqual({
        method: "GET",
        path: "/items/{id}",
        query: [],
      });
    });

    it("should take the value of a binding over the default", () => {
      const page = parameter("page", "query", "1");
      const sent = icd.httpRequestZ.parse({ path: "/a", parameters: [page] });
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(page.key, "2")]).query,
      ).toEqual([{ parameter: "page", value: "2" }]);
    });
  });
});
