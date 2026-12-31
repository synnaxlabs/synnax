// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Article } from "@/components/article";

const segments = (url: string, title?: string): string[] => {
  const { container } = render(<Article.Breadcrumb url={url} title={title} />);
  return Array.from(container.querySelectorAll("a"), (a) => a.textContent ?? "");
};

describe("Breadcrumb", () => {
  it("should name a page outside the nav by its title, with its casing", () => {
    expect(
      segments("/reference/ni-cdaq", "Data acquisition and control with an NI cDAQ"),
    ).toEqual(["Reference", "Data acquisition and control with an NI cDAQ"]);
  });

  it("should lay out a title as text, not as an icon", () => {
    const { container } = render(
      <Article.Breadcrumb url="/reference/ni-cdaq" title="Using an NI cDAQ" />,
    );
    const last = container.querySelector("a:last-of-type");
    expect(last?.classList.contains("lyra--square")).toBe(false);
  });

  it("should name a reference page by its nav labels", () => {
    expect(segments("/reference/hardware/opc-ua", "OPC UA")).toEqual([
      "Reference",
      "Hardware",
      "OPC UA",
    ]);
  });

  it("should show a fully backticked title as code", () => {
    const { container } = render(
      <Article.Breadcrumb
        url="/reference/control/arc/standard-library/math"
        title="`math`"
      />,
    );
    expect(container.querySelector("a:last-of-type code")?.textContent).toBe("math");
  });

  it("should throw for a route that has no name", () => {
    expect(() =>
      render(<Article.Breadcrumb url="/reference/drafts/post" title="Post" />),
    ).toThrow("no breadcrumb name for /reference/drafts");
  });
});
