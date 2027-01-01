// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import type { ReactElement, UIEvent } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Portal } from "@/portal";

const CONTENT_SIZE = 1000;
const HOST_SIZE = 100;

interface HarnessProps {
  /** The region that hosts the content, or absent while the content is detached. */
  slot?: "a" | "b";
  /** The width and height of region b. */
  sizeB?: number;
  onScroll: (left: number, top: number) => void;
}

const Harness = ({ slot, sizeB = HOST_SIZE, onScroll }: HarnessProps): ReactElement => {
  const handleScroll = ({ currentTarget: el }: UIEvent<HTMLDivElement>) =>
    onScroll(el.scrollLeft, el.scrollTop);
  return (
    <Portal.Context>
      <Portal.In itemKey="tab">
        <div
          role="region"
          aria-label="scroller"
          style={{ width: "100%", height: "100%", overflow: "auto" }}
          onScroll={handleScroll}
        >
          <div style={{ width: CONTENT_SIZE, height: CONTENT_SIZE }} />
        </div>
      </Portal.In>
      <div style={{ width: HOST_SIZE, height: HOST_SIZE }}>
        {slot === "a" && <Portal.Out itemKey="tab" style={{ height: "100%" }} />}
      </div>
      <div style={{ width: sizeB, height: sizeB }}>
        {slot === "b" && <Portal.Out itemKey="tab" style={{ height: "100%" }} />}
      </div>
    </Portal.Context>
  );
};

const onNestedScroll = vi.fn();

// As a panel that holds a mosaic of tabs.
const Nested = ({ outer, inner }: Record<"outer" | "inner", boolean>): ReactElement => (
  <Portal.Context>
    <Portal.In itemKey="panel">
      <Harness slot={inner ? "a" : undefined} onScroll={onNestedScroll} />
    </Portal.In>
    {outer && <Portal.Out itemKey="panel" />}
  </Portal.Context>
);

describe("Portal scroll offsets", () => {
  beforeEach(() => onNestedScroll.mockClear());

  const renderScrolled = async () => {
    const onScroll = vi.fn();
    const c = render(<Harness slot="a" onScroll={onScroll} />);
    const el = c.getByRole("region", { name: "scroller" });
    el.scrollTo({ left: 300, top: 200, behavior: "instant" });
    await expect.poll(() => onScroll.mock.lastCall).toEqual([300, 200]);
    return { ...c, el, onScroll };
  };

  it("should keep the offsets of content that detaches and comes back", async () => {
    const { el, onScroll, rerender } = await renderScrolled();
    rerender(<Harness onScroll={onScroll} />);
    expect(el.isConnected).toBe(false);
    rerender(<Harness slot="a" onScroll={onScroll} />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });

  it("should keep the offsets of content that moves to another host", async () => {
    const { el, onScroll, rerender } = await renderScrolled();
    rerender(<Harness slot="b" onScroll={onScroll} />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });

  it("should report the lost offset of content that fits its new host", async () => {
    const { el, onScroll, rerender } = await renderScrolled();
    rerender(<Harness slot="b" sizeB={CONTENT_SIZE} onScroll={onScroll} />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([0, 0]);
    await expect.poll(() => onScroll.mock.lastCall).toEqual([0, 0]);
  });

  it("should keep an offset when a scroll event arrives after the detach", async () => {
    const { el, onScroll, rerender } = await renderScrolled();
    el.scrollTo({ left: 310, top: 200, behavior: "instant" });
    rerender(<Harness onScroll={onScroll} />);
    // The browser can drop the queued event, so send the one it would deliver.
    el.dispatchEvent(new Event("scroll"));
    rerender(<Harness slot="a" onScroll={onScroll} />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });

  it("should keep the offsets when the Out renders before the In", async () => {
    const onScroll = vi.fn();
    const Reversed = ({ hosted }: { hosted: boolean }): ReactElement => (
      <Portal.Context>
        {hosted && <Portal.Out itemKey="tab" style={{ width: HOST_SIZE }} />}
        <Portal.In itemKey="tab">
          <div
            role="region"
            aria-label="scroller"
            style={{ overflow: "auto" }}
            onScroll={(e) => onScroll(e.currentTarget.scrollLeft)}
          >
            <div style={{ width: CONTENT_SIZE, height: 10 }} />
          </div>
        </Portal.In>
      </Portal.Context>
    );
    const { getByRole, rerender } = render(<Reversed hosted />);
    const el = getByRole("region", { name: "scroller" });
    el.scrollTo({ left: 300, behavior: "instant" });
    await expect.poll(() => onScroll.mock.lastCall).toEqual([300]);
    rerender(<Reversed hosted={false} />);
    rerender(<Reversed hosted />);
    expect(el.scrollLeft).toBe(300);
  });

  const renderNested = async () => {
    const c = render(<Nested outer inner />);
    const el = c.getByRole("region", { name: "scroller" });
    el.scrollTo({ left: 300, top: 200, behavior: "instant" });
    await expect.poll(() => onNestedScroll.mock.lastCall).toEqual([300, 200]);
    return { ...c, el };
  };

  it("should keep the offsets of content whose outer portal hides and shows", async () => {
    const { el, rerender } = await renderNested();
    rerender(<Nested outer={false} inner />);
    expect(el.isConnected).toBe(false);
    rerender(<Nested outer inner />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });

  it("should keep the offsets when both portals show in one commit", async () => {
    const { el, rerender } = await renderNested();
    rerender(<Nested outer={false} inner={false} />);
    rerender(<Nested outer inner />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });

  it("should keep the offsets of content hosted while its outer portal is detached", async () => {
    const { el, rerender } = await renderNested();
    rerender(<Nested outer inner={false} />);
    // The outer portal shows once without the inner content.
    rerender(<Nested outer={false} inner={false} />);
    rerender(<Nested outer inner={false} />);
    rerender(<Nested outer={false} inner={false} />);
    rerender(<Nested outer={false} inner />);
    expect(el.isConnected).toBe(false);
    rerender(<Nested outer inner />);
    expect([el.scrollLeft, el.scrollTop]).toEqual([300, 200]);
  });
});
