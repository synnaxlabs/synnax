// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Telem } from "@/telem";

describe("resolveDataTypeIcon", () => {
  it.each([
    [DataType.BOOLEAN, Icon.Boolean],
    [DataType.JSON, Icon.JSON],
    [DataType.BYTES, Icon.Binary],
    [DataType.VIDEO, Icon.Video],
    [DataType.INT8, Icon.Binary],
    [DataType.INT16, Icon.Binary],
    [DataType.INT32, Icon.Binary],
    [DataType.INT64, Icon.Binary],
    [DataType.UINT8, Icon.Binary],
    [DataType.UINT16, Icon.Binary],
    [DataType.UINT32, Icon.Binary],
    [DataType.UINT64, Icon.Binary],
    [DataType.FLOAT32, Icon.Decimal],
    [DataType.FLOAT64, Icon.Decimal],
    [DataType.STRING, Icon.String],
    [DataType.UUID, Icon.String],
    [DataType.TIMESTAMP, Icon.Time],
    // A data type as a string.
    ["float64", Icon.Decimal],
    [new DataType(""), undefined],
  ])("should give the icon of %s", (dataType, icon) => {
    expect(Telem.resolveDataTypeIcon(dataType)).toBe(icon);
  });
});
