// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sideGaps } from "@synnaxlabs/lyra/styletest";
import { render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { server } from "vitest/browser";

import { RecordPage } from "@/platform/record-page";

interface PaneProps {
  width: number;
  /** The height of the content of the page. */
  content: number;
}

const Pane = ({ width, content }: PaneProps): ReactElement => (
  <div style={{ width, height: 500 }}>
    <RecordPage.Page>
      <div style={{ height: content }}>Content</div>
    </RecordPage.Page>
  </div>
);

const measure = () => {
  const content = screen.getByText("Content");
  const box = content.closest(".console-record-page__scroll");
  if (box == null) throw new Error("the page has no scroll box");
  return {
    ...sideGaps(content, box),
    scrolls: box.scrollHeight > box.clientHeight,
    overflows: box.scrollWidth > box.clientWidth,
  };
};

describe("RecordPage.Page", () => {
  it.each([400, 560, 800, 1400])(
    "should keep the place of its content when it starts to scroll at %i px wide",
    (width) => {
      const { rerender } = render(<Pane width={width} content={20} />);
      const short = measure();
      expect(short).toMatchObject({ scrolls: false, overflows: false });
      // Only WebKit shows a scroll bar here.
      if (server.browser === "webkit") expect(short.right).toBe(short.left);
      rerender(<Pane width={width} content={2000} />);
      expect(measure()).toEqual({ ...short, scrolls: true });
    },
  );
});
