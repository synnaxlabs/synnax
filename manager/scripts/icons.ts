// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Draws the icons of the tray, the Core, and the Driver from the Synnax mark, on macOS:
// `node scripts/icons.ts`. Each image of the tray holds the frames of `Frame` in
// `src-tauri/src/tray.rs`, side by side.

import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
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

interface Tile {
  /** The colors at the top and the bottom of the tile. */
  fill: [string, string];
  mark: string;
  /** Sets a light tile apart from a light background. */
  edge?: string;
}

const CORE: Tile = {
  fill: ["#ffffff", "#e6eaf0"],
  mark: "url(#mark)",
  edge: "#b9c0ca",
};
const DRIVER: Tile = { fill: ["#43c06c", "#1c7a3f"], mark: "white" };

/** Draws a tile with the size and place that the icon of the Console has. */
const tile = async ({ fill, mark, edge }: Tile, size: number): Promise<Buffer> => {
  // The edge stays visible in the smallest images.
  const width = Math.max(8, 768 / size);
  await page.setViewportSize({ width: size, height: size });
  await page.setContent(`
    <style>body { margin: 0; } svg { display: block; }</style>
    <svg viewBox="0 0 1024 1024" width="${size}" height="${size}">
      <linearGradient id="fill" x2="0" y2="1">
        <stop stop-color="${fill[0]}"/><stop offset="1" stop-color="${fill[1]}"/>
      </linearGradient>
      <linearGradient id="mark" gradientUnits="userSpaceOnUse" x1="163" y1="29" x2="38" y2="162">
        <stop stop-color="#2696ec"/><stop offset="1" stop-color="#342692"/>
      </linearGradient>
      <rect x="100" y="100" width="824" height="824" rx="186" fill="url(#fill)"/>
      ${edge == null ? "" : `<rect x="${100 + width / 2}" y="${100 + width / 2}" width="${824 - width}" height="${824 - width}" rx="${186 - width / 2}" fill="none" stroke="${edge}" stroke-width="${width}"/>`}
      <path d="${MARK}" fill="${mark}" transform="translate(229.6 246.9) scale(2.8)"/>
    </svg>`);
  return await page.screenshot({ omitBackground: true });
};

/** Writes a Windows icon, which is a list of PNG images behind a small header. */
const writeICO = async (icon: Tile, path: string): Promise<void> => {
  const sizes = [16, 24, 32, 48, 64, 256];
  const header = Buffer.alloc(6 + 16 * sizes.length);
  header.writeUInt16LE(1, 2);
  header.writeUInt16LE(sizes.length, 4);
  const images: Buffer[] = [];
  let offset = header.length;
  for (const [i, size] of sizes.entries()) {
    const image = await tile(icon, size);
    const entry = 6 + 16 * i;
    // A size of 256 does not fit in a byte, and 0 stands for it.
    header.writeUInt8(size % 256, entry);
    header.writeUInt8(size % 256, entry + 1);
    header.writeUInt16LE(1, entry + 4);
    header.writeUInt16LE(32, entry + 6);
    header.writeUInt32LE(image.length, entry + 8);
    header.writeUInt32LE(offset, entry + 12);
    offset += image.length;
    images.push(image);
  }
  writeFileSync(path, Buffer.concat([header, ...images]));
};

const writeICNS = async (icon: Tile, path: string): Promise<void> => {
  const parent = mkdtempSync(join(tmpdir(), "icons-"));
  const dir = join(parent, "icon.iconset");
  mkdirSync(dir);
  for (const size of [16, 32, 128, 256, 512]) {
    const name = `icon_${size}x${size}`;
    writeFileSync(join(dir, `${name}.png`), await tile(icon, size));
    writeFileSync(join(dir, `${name}@2x.png`), await tile(icon, 2 * size));
  }
  execFileSync("iconutil", ["--convert", "icns", "--output", path, dir]);
  rmSync(parent, { recursive: true });
};

const ICONS = join(ROOT, "src-tauri/icons");
await writeICNS(CORE, join(ICONS, "icon.icns"));
await writeICO(CORE, join(ICONS, "icon.ico"));
writeFileSync(join(ICONS, "icon.png"), await tile(CORE, 256));
await writeICO(DRIVER, join(ROOT, "../driver/icon.ico"));
await browser.close();
