// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Linter } from "eslint";
import { describe, expect, it } from "vitest";

import { reactCompiled } from "./index";

const VOID_ASYNC = "Do not void an async function that you call at once";

const lint = (code: string): string[] =>
  new Linter()
    .verify(code, [{ files: ["**/*.js"] }, reactCompiled], "file.js")
    .map(({ message }) => message);

describe("restricted syntax", () => {
  describe("voided async function", () => {
    it("should report a voided async arrow function that is called at once", () => {
      expect(lint("void (async () => {})();")).toEqual([
        expect.stringContaining(VOID_ASYNC),
      ]);
    });

    it("should report a voided async function expression that is called at once", () => {
      expect(lint("void (async function () {})();")).toEqual([
        expect.stringContaining(VOID_ASYNC),
      ]);
    });

    it("should allow a voided call to a named function", () => {
      expect(lint("const run = async () => {}; void run();")).toEqual([]);
    });

    it("should allow a call with a catch handler", () => {
      expect(lint("const run = async () => {}; run().catch(console.error);")).toEqual(
        [],
      );
    });

    it("should allow a voided sync function that is called at once", () => {
      expect(lint("void (() => {})();")).toEqual([]);
    });
  });
});
