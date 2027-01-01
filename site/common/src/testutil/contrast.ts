// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** The WCAG relative luminance of a computed color, painted to read its sRGB bytes. */
const luminance = (color: string): number => {
  // WebKit on Windows has no OffscreenCanvas.
  const ctx = document.createElement("canvas").getContext("2d")!;
  ctx.fillStyle = color;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b] = [...ctx.getImageData(0, 0, 1, 1).data].map((byte) => {
    const c = byte / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};

/** @returns the WCAG contrast ratio of two computed colors. */
export const contrast = (a: string, b: string): number => {
  const [dark, light] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (light + 0.05) / (dark + 0.05);
};

/** @returns the color seen where a translucent computed color covers an opaque one. */
export const blend = (under: string, over: string): string => {
  const ctx = document.createElement("canvas").getContext("2d")!;
  [under, over].forEach((color) => {
    ctx.fillStyle = color;
    ctx.fillRect(0, 0, 1, 1);
  });
  return `rgb(${[...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3).join(", ")})`;
};
