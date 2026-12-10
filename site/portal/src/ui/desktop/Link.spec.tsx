// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { runtime } from "@synnaxlabs/x";
import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { HASH_A } from "@/server/license/testutil";
import { Desktop } from "@/ui/desktop";
import { stubBackground } from "@/ui/testutil";

const MOD = runtime.getOS() === "macOS" ? { metaKey: true } : { ctrlKey: true };

describe("Desktop.Link", () => {
  stubBackground();

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("should link the machine on Mod+Enter", () => {
    const fetch = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(() => new Promise(() => {}));
    render(
      <Desktop.Link
        state="state"
        fingerprint={[HASH_A]}
        name="Test stand"
        email="ada@acme.co"
        problem={null}
        consent="notice"
      />,
    );
    fireEvent.keyDown(document.body, { key: "Enter", ...MOD });
    expect(fetch).toHaveBeenCalledWith(
      "/api/desktop/link",
      expect.objectContaining({ method: "POST" }),
    );
  });
});
