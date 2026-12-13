// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { SOURCES } from "@/components/sdks/samples";

describe("SDK samples", () => {
  // A number written to a timestamp channel reads as nanoseconds, so Date.now()
  // stores a time in January 1970.
  it("should write the time in nanoseconds in the TypeScript sample", () => {
    expect(SOURCES.typescript.write).not.toContain("Date.now()");
    expect(SOURCES.typescript.write).toContain("time: TimeStamp.now(),");
  });
});
