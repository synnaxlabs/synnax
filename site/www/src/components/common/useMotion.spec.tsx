// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { renderToString } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

import { useMotion } from "@/components/common/useMotion";

const Probe = () => String(useMotion());

describe("useMotion", () => {
  it("should be false on the server, so a graphic starts still", () => {
    expect(renderToString(<Probe />)).toBe("false");
  });

  it("should follow the setting of the visitor", () => {
    const query = new EventTarget();
    let matches = false;
    vi.stubGlobal("matchMedia", () =>
      Object.defineProperty(query, "matches", {
        get: () => matches,
        configurable: true,
      }),
    );
    const { result } = renderHook(useMotion);
    expect(result.current).toBe(true);
    matches = true;
    act(() => {
      query.dispatchEvent(new Event("change"));
    });
    expect(result.current).toBe(false);
  });
});
