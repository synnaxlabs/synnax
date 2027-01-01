// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { unescapeHTML } from "./html";

describe("html", () => {
  describe("unescapeHTML", () => {
    it("should unescape named and numeric entities", () => {
      expect(unescapeHTML("&amp;&#38;&lt;&#60;&gt;&#62;&apos;&#39;&quot;&#34;")).toBe(
        `&&<<>>''""`,
      );
    });

    it("should leave other entities as they are", () => {
      expect(unescapeHTML("&nbsp;&#x27;")).toBe("&nbsp;&#x27;");
    });

    it("should reverse escapeHTML", () => {
      const text = `a & b <c> 'd' "e" &amp;`;
      expect(unescapeHTML(strings.escapeHTML(text))).toBe(text);
    });
  });
});
