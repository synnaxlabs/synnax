// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";

describe("resolveIcon", () => {
  it("should return Icon.Channel when no channel is provided", () => {
    expect(Channel.resolveIcon()).toBe(Icon.Channel);
  });

  it.each([
    [
      "a calculated channel",
      { dataType: DataType.FLOAT32, calculated: true, virtual: true },
      Icon.Calculation,
    ],
    ["a float channel", { dataType: DataType.FLOAT32 }, Icon.Decimal],
    ["an integer channel", { dataType: DataType.INT32 }, Icon.Binary],
    ["a timestamp channel", { dataType: DataType.TIMESTAMP }, Icon.Time],
  ])("should return the icon of %s", (_, fields, icon) => {
    const ch = channel.payloadZ.parse({ key: 1, name: "ch", ...fields });
    expect(Channel.resolveIcon(ch)).toBe(icon);
  });
});
