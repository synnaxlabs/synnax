// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { ResizeObserver } from "@juggle/resize-observer";
import { runtime } from "@synnaxlabs/x";
import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import type { Invited } from "@/server/invitation";
import { Invitations } from "@/ui/invitations";

const NOW = new Date("2026-12-01T00:00:00Z");

const INVITED = {
  invitation: {
    key: "inv_acme",
    email: "ada@acme.co",
    role: "member",
    expiresAt: new Date("2026-12-08T00:00:00Z"),
  },
  team: { name: "Acme" },
} as Invited;

const MOD = runtime.getOS() === "macOS" ? { metaKey: true } : { ctrlKey: true };

describe("Invitations.Accept", () => {
  // jsdom lacks the ResizeObserver, matchMedia, and canvas that Lyra's background uses.
  beforeAll(() => {
    vi.stubGlobal("ResizeObserver", ResizeObserver);
    vi.stubGlobal("matchMedia", (media: string): MediaQueryList =>
      Object.assign(new EventTarget(), {
        media,
        matches: false,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
      }),
    );
    HTMLCanvasElement.prototype.getContext = () => null;
  });

  afterAll(() => {
    vi.unstubAllGlobals();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("should join the team on Mod+Enter", () => {
    const fetch = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(() => new Promise(() => {}));
    render(
      <Invitations.Accept
        invited={INVITED}
        viewer={{ email: "ada@acme.co", addresses: ["ada@acme.co"] }}
        now={NOW}
      />,
    );
    fireEvent.keyDown(document.body, { key: "Enter", ...MOD });
    expect(fetch).toHaveBeenCalledWith(
      "/api/invitations/inv_acme/accept",
      expect.objectContaining({ method: "POST" }),
    );
  });
});
