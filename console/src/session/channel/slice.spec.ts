// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Channel } from "@/session/channel";

describe("Channel Slice", () => {
  it("should show every fact by default", () => {
    expect(Channel.ZERO_SLICE_STATE.toolbar.hidden).toEqual([]);
  });

  it("should keep the facts that a person hides", () => {
    const state = Channel.reducer(undefined, Channel.setHiddenFacts(["device"]));
    expect(Channel.sliceStateZ.parse(state).toolbar.hidden).toEqual(["device"]);
  });
});
