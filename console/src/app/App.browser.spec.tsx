// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/App.css";

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Code } from "@/platform/code";

const textWidth = (el: Element): number => {
  const range = document.createRange();
  range.selectNodeContents(el);
  return range.getBoundingClientRect().width;
};

describe("App", () => {
  it("should draw a Geist Mono pair such as ~= in code as two characters", async () => {
    const { getByLabelText } = await renderThemed(
      <>
        <Code.Snippet label="pair" code={[["~="]]} />
        <Code.Snippet label="plain" code={[["ab"]]} />
      </>,
    );
    await document.fonts.load('1em "Geist Mono"');
    const pair = getByLabelText("pair", { exact: true }).element();
    const plain = getByLabelText("plain", { exact: true }).element();
    expect(textWidth(pair)).toBe(textWidth(plain));
  });

  it("should show the box where its two scroll bars meet", async () => {
    const { container } = await renderThemed(
      <div style={{ width: 60, height: 60, overflow: "scroll", background: "blue" }}>
        <div style={{ width: 200, height: 200 }} />
      </div>,
    );
    const element = container.firstElementChild;
    if (element == null) throw new Error("the box did not render");
    const shot = await page.screenshot({ element, save: false });
    const png = await fetch(`data:image/png;base64,${shot}`);
    const image = await createImageBitmap(await png.blob());
    const ctx = new OffscreenCanvas(image.width, image.height).getContext("2d");
    if (ctx == null) throw new Error("no 2D canvas context");
    ctx.drawImage(image, 0, 0);
    const { data } = ctx.getImageData(image.width - 3, image.height - 3, 1, 1);
    expect([...data]).toEqual([0, 0, 255, 255]);
  });
});
