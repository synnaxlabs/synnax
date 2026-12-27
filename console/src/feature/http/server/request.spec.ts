// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";
import { join } from "node:path";

import { icd } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";

interface RequestCase {
  name: string;
  path: string;
  parameters: Array<{
    name: string;
    location: icd.HTTPParameterLocation;
    value?: string;
    default?: string;
  }>;
  expected: { path: string; query: Array<{ parameter: string; value: string }> };
}

// The HTTP requests that the Core, the Driver, and the Python client also fill.
const vectors: { cases: RequestCase[] } = JSON.parse(
  readFileSync(
    join(import.meta.dirname, "../../../../../core/testdata/httprequest/vectors.json"),
    "utf8",
  ),
);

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

    it.each(vectors.cases)(
      "should fill $name as the Core and the Driver fill it",
      (c) => {
        const parameters = c.parameters.map((p) =>
          parameter(p.name, p.location, p.default),
        );
        const bindings = c.parameters.flatMap((p, i) =>
          p.value == null ? [] : [value(parameters[i].key, p.value)],
        );
        const sent = icd.httpRequestZ.parse({ path: c.path, parameters });
        const { path, query } = HTTP.Server.requestOf({ http: sent }, bindings);
        expect(path).toBe(c.expected.path);
        expect(query).toEqual(expect.arrayContaining(c.expected.query));
        expect(query).toHaveLength(c.expected.query.length);
      },
    );
  });
});
