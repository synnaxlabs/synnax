// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ControlSystemGraphic } from "@/components/automate/ControlSystemGraphic";

describe("ControlSystemGraphic", () => {
  it("should label three rows of twelve ticks", () => {
    const { container } = render(<ControlSystemGraphic />);
    const labels = [...container.querySelectorAll("text")].map((t) => t.textContent);
    expect(labels).toEqual(["Auto 0", "Auto 1", "Auto 2"]);
    expect(container.querySelectorAll('circle[r="4"]')).toHaveLength(36);
  });

  it("should be three quarters as tall as it is wide", () => {
    const { container } = render(<ControlSystemGraphic size={400} />);
    expect(container.querySelector("svg")!.getAttribute("viewBox")).toBe("0 0 400 300");
  });

  it("should animate without a style element, which the CSP would block", () => {
    const { container } = render(<ControlSystemGraphic size={400} />);
    expect(container.querySelector("style")).toBeNull();
    const sweep = container.querySelector("animateTransform")!;
    expect(sweep.getAttribute("values")).toBe("0;256;0;0");
    expect(container.querySelectorAll("animate")).toHaveLength(108);
  });

  it("should pause for a visitor who asks for less motion", () => {
    const pauseAnimations = vi.fn();
    // jsdom has no SVG animation.
    Object.assign(SVGSVGElement.prototype, { pauseAnimations });
    render(<ControlSystemGraphic />);
    expect(pauseAnimations).not.toHaveBeenCalled();
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    render(<ControlSystemGraphic />);
    expect(pauseAnimations).toHaveBeenCalledOnce();
  });

  it("should give each graphic its own gradients", () => {
    const { container } = render(
      <>
        <ControlSystemGraphic />
        <ControlSystemGraphic />
      </>,
    );
    const [a, b] = [...container.querySelectorAll("svg")];
    expect(a.querySelector("radialGradient")!.id).not.toBe(
      b.querySelector("radialGradient")!.id,
    );
    for (const svg of [a, b])
      for (const el of svg.querySelectorAll("[fill^='url(#']"))
        expect(svg.querySelector(el.getAttribute("fill")!.slice(4, -1))).not.toBeNull();
  });
});
