// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/session/channel";
import { createMinimalStore, createStoreWrapper } from "@/testutil";

describe("channel selectors", () => {
  it("should return the facts that a person hides", () => {
    const store = createMinimalStore({
      reducer: { [Channel.SLICE_NAME]: Channel.reducer },
    });
    const { result } = renderHook(() => Channel.useSelectHiddenFacts(), {
      wrapper: createStoreWrapper(store),
    });
    expect(result.current).toEqual([]);
    act(() => {
      store.dispatch(Channel.setHiddenFacts(["port", "value"]));
    });
    expect(result.current).toEqual(["port", "value"]);
  });
});
