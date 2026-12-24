// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Draws the icons of the tray from the Synnax mark: `node scripts/icons.ts`. Each image
// holds the frames of `Frame` in `src-tauri/src/tray.rs`, side by side.

import { readFileSync } from "node:fs";
import { join } from "node:path";

import { webkit } from "playwright";

const ROOT = join(import.meta.dirname, "..");
const LOGO = join(ROOT, "../lyra/static/logo/icon-black-transparent.svg");
const [, MARK] = /\sd="([^"]+)"/.exec(readFileSync(LOGO, "utf8")) ?? [];
const ERROR = "#f5242e";
// The center of the badge, in the 24 by 24 units of a frame.
const X = 19.2;
const Y = 5.2;

/** The dots, with the one that is faint in this frame. */
const dots = (faint: number): string =>
  [X - 4.7, X - 0.75, X + 3.2]
    .map(
      (x, i) =>
        `<circle cx="${x}" cy="${Y}" r="1.6" opacity="${i === faint ? 0.25 : 1}"/>`,
    )
    .join("");

interface Frame {
  badge?: string;
  /** The opacity of the mark. */
  mark?: number;
  error?: boolean;
}

const FRAMES: Frame[] = [
  {},
  { badge: dots(0) },
  { badge: dots(1) },
  { badge: dots(2) },
  {
    badge: `<rect x="${X - 3.6}" y="${Y - 3.6}" width="7.2" height="7.2" rx="1"/>`,
    mark: 0.6,
  },
  {
    badge: `<rect x="${X - 1.3}" y="${Y - 5}" width="2.6" height="6" rx="0.8"/><rect x="${X - 1.3}" y="${Y + 2.4}" width="2.6" height="2.6" rx="0.8"/>`,
    error: true,
  },
  {
    badge: `<path d="M${X - 2.6},${Y - 2} a2.7,2.7 0 1 1 3.9,2.4 q-1.3,0.7 -1.3,1.9 M${X},${Y + 4.7} v0.2" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/>`,
    mark: 0.45,
  },
];

const draw = ({ badge, mark = 1, error }: Frame, i: number, tinted: boolean): string =>
  badge == null
    ? `<g transform="translate(${24 * i})"><path d="${MARK}" transform="translate(1.3 1.9) scale(0.107)"/></g>`
    : `<g transform="translate(${24 * i})">
        <g mask="url(#cut)"><path d="${MARK}" opacity="${mark}" transform="translate(0.3 5.6) scale(0.096)"/></g>
        <g ${tinted && error ? `color="${ERROR}" fill="${ERROR}"` : ""}>${badge}</g>
      </g>`;

const SHEETS = [
  // macOS gives a template image the color of the menu bar.
  { name: "tray-macos", size: 36, color: "black", tinted: false },
  ...[16, 32].flatMap((size) => [
    { name: `tray-light-${size}`, size, color: "black", tinted: true },
    { name: `tray-dark-${size}`, size, color: "white", tinted: true },
  ]),
];

const browser = await webkit.launch();
const page = await browser.newPage();
for (const { name, size, color, tinted } of SHEETS) {
  const width = FRAMES.length * size;
  await page.setViewportSize({ width, height: size });
  await page.setContent(`
    <style>body { margin: 0; color: ${color}; } svg { display: block; }</style>
    <svg viewBox="0 0 ${24 * FRAMES.length} 24" width="${width}" height="${size}" fill="currentColor">
      <mask id="cut"><rect width="24" height="24" fill="white"/><circle cx="${X}" cy="${Y}" r="5.9" fill="black"/></mask>
      ${FRAMES.map((frame, i) => draw(frame, i, tinted)).join("")}
    </svg>`);
  await page.screenshot({
    path: join(ROOT, `src-tauri/icons/${name}.png`),
    omitBackground: true,
  });
}
await browser.close();
