// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { contactHref, trackArrivals } from "@/components/contact/link";

describe("contact link", () => {
  const posthog = { capture: vi.fn() };

  const sent = (): unknown[] =>
    posthog.capture.mock.calls.map(([event, properties]) => [event, properties]);

  beforeAll(() => {
    window.history.replaceState(null, "", "/contact");
    vi.stubGlobal("posthog", posthog);
    trackArrivals();
  });

  beforeEach(() => {
    posthog.capture.mockClear();
    vi.stubGlobal("posthog", posthog);
    window.history.replaceState(null, "", "/contact");
  });

  const follow = async (href: string): Promise<void> => {
    const changed = new Promise((resolve) => {
      window.addEventListener("hashchange", resolve, { once: true });
    });
    window.location.href = href;
    await changed;
  };

  it("should send the location of the link that opened the page", () => {
    window.history.replaceState(null, "", contactHref("hero"));
    trackArrivals();
    expect(sent()).toEqual([["contact_clicked", { location: "hero" }]]);
  });

  it("should count an arrival once when the page reloads", () => {
    window.history.replaceState(null, "", `/contact?utm_source=x#from-hero`);
    trackArrivals();
    trackArrivals();
    expect(sent()).toHaveLength(1);
    expect(window.location.pathname + window.location.search).toBe(
      "/contact?utm_source=x",
    );
    expect(window.location.hash).toBe("");
  });

  it("should send the location of a link followed on the contact page", async () => {
    await follow(contactHref("header"));
    expect(sent()).toEqual([["contact_clicked", { location: "header" }]]);
  });

  it("should send nothing for a visitor who came another way", () => {
    trackArrivals();
    expect(posthog.capture).not.toHaveBeenCalled();
  });

  it("should leave another fragment alone", async () => {
    await follow("/contact#contact-form");
    expect(posthog.capture).not.toHaveBeenCalled();
    expect(window.location.hash).toBe("#contact-form");
  });
});
