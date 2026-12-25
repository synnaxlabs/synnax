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
// A frame is 24 by 24 units, with a margin of 2. The mark has the same size and place
// in each one, and the badge cuts its shape and a gap out of the top right corner.
const PLACE = "translate(2 2.6) scale(0.1)";
const GAP = 1.5;
const X = 18.8;
const TOP = 2;

/** The dots, with the one that is faint in this frame. */
const dots = (faint: number): string =>
  [14.4, 17.5, 20.6]
    .map(
      (x, i) =>
        `<circle cx="${x}" cy="${TOP + 1.4}" r="1.2" ${i === faint ? 'class="faint"' : ""}/>`,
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
    badge: `<rect x="${X - 3.2}" y="${TOP}" width="6.4" height="6.4" rx="0.9"/>`,
    mark: 0.6,
  },
  {
    badge: `<rect x="${X - 1.25}" y="${TOP}" width="2.5" height="5.6" rx="0.8"/><rect x="${X - 1.25}" y="${TOP + 6.7}" width="2.5" height="2.5" rx="0.8"/>`,
    error: true,
  },
  {
    badge: `<path d="M${X - 2.2},${TOP + 2.9} a2.2,2.2 0 1 1 3.3,1.9 q-1.1,0.6 -1.1,1.6 M${X},${TOP + 8.2} v0.1" class="line"/>`,
    mark: 0.45,
  },
  {
    badge: `<path d="M${X},${TOP + 0.9} v6.6 m-2.9,-2.9 l2.9,2.9 l2.9,-2.9" class="line"/>`,
  },
];

const draw = ({ badge = "", mark = 1, error }: Frame, i: number, tinted: boolean) =>
  `<g transform="translate(${24 * i})">
    <mask id="cut-${i}"><rect width="24" height="24" fill="white"/><g class="cut">${badge}</g></mask>
    <g mask="url(#cut-${i})"><path d="${MARK}" opacity="${mark}" transform="${PLACE}"/></g>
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
    <style>
      body { margin: 0; color: ${color}; }
      svg { display: block; }
      .faint { opacity: 0.25; }
      .line { fill: none; stroke: currentColor; stroke-width: 1.8; stroke-linecap: round; stroke-linejoin: round; }
      .cut * { fill: black; stroke: black; stroke-width: ${2 * GAP}; opacity: 1; }
      .cut .line { fill: none; stroke-width: ${1.8 + 2 * GAP}; }
    </style>
    <svg viewBox="0 0 ${24 * FRAMES.length} 24" width="${width}" height="${size}" fill="currentColor">
      ${FRAMES.map((frame, i) => draw(frame, i, tinted)).join("")}
    </svg>`);
  await page.screenshot({
    path: join(ROOT, `src-tauri/icons/${name}.png`),
    omitBackground: true,
  });
}
await browser.close();
