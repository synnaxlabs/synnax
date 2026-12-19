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

import { BROWSERS, NEWER_SUPPORTED_FEATURES } from "./browsers";
import { published } from "./index";

const lint = (code: string): string[] =>
  new Linter()
    .verify(code, [{ files: ["**/*.js"] }, published], "file.js")
    .map(({ message }) => message);

describe("browsers", () => {
  it("should give the minimums as a Browserslist query", () => {
    expect(BROWSERS).toBe(
      "chrome >= 122, and_chr >= 122, edge >= 122, firefox >= 127, safari >= 17.4, " +
        "ios_saf >= 17.4",
    );
  });

  it("should list the newer features that each minimum supports", () => {
    expect(NEWER_SUPPORTED_FEATURES).toEqual(
      expect.arrayContaining([
        "abortsignal-any",
        "array-group",
        "promise-withresolvers",
        "set-methods",
      ]),
    );
  });

  it("should not list a feature that a minimum does not support", () => {
    // Firefox 127 has none of these.
    for (const id of ["resizable-buffers", "iterator-methods", "promise-try"])
      expect(NEWER_SUPPORTED_FEATURES).not.toContain(id);
  });

  it("should not list a feature that a mobile minimum does not support", () => {
    // Chrome Android 122 has no shared workers, and iOS Safari 17.4 has no popover.
    for (const id of ["shared-workers", "popover"])
      expect(NEWER_SUPPORTED_FEATURES).not.toContain(id);
  });

  it("should allow an API that each minimum has", () => {
    expect(lint("Promise.withResolvers(); AbortSignal.any([]);")).toEqual([]);
  });

  it("should report an API that a minimum does not have", () => {
    expect(lint("Promise.try(() => 1);")).toEqual([
      expect.stringContaining("Feature ID: promise-try"),
    ]);
  });
});
