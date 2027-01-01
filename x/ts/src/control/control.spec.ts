// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { control } from "@/control";

describe("control", () => {
  describe("subjectZ", () => {
    it("should accept a subject with a key and a name", () => {
      expect(control.subjectZ.safeParse({ key: "k", name: "Writer" }).success).toBe(
        true,
      );
    });

    it("should reject a subject with an empty name", () => {
      expect(control.subjectZ.safeParse({ key: "k", name: "" }).success).toBe(false);
    });

    it("should reject a subject with an empty key", () => {
      expect(control.subjectZ.safeParse({ key: "", name: "Writer" }).success).toBe(
        false,
      );
    });
  });
});
