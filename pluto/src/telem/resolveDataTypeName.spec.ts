// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Telem } from "@/telem";

describe("resolveDataTypeName", () => {
  it.each([
    [DataType.FLOAT64, "float64"],
    [DataType.TIMESTAMP, "Timestamp"],
    [DataType.BOOLEAN, "Boolean"],
    [DataType.STRING, "String"],
    [DataType.UUID, "UUID"],
    [DataType.JSON, "JSON"],
    // A data type as a string.
    ["uuid", "UUID"],
  ])("should write %s as %s", (dataType, name) => {
    expect(Telem.resolveDataTypeName(dataType)).toBe(name);
  });
});
