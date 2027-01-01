// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { text } from "@synnaxlabs/x";

import { Component } from "@/component";
import { fontSize } from "@/theme/fontSize";
import type { ThemeSpec } from "@/theme/theme";

/** The canvas face: Inter, Inter with tabular digits ("Inter Tabular"), or code. */
export type FontVariant = "prose" | "numeric" | "code";

interface FontStringBaseOptions {
  weight?: text.Weight;
  variant?: FontVariant;
}

interface LevelFontStringOptions extends FontStringBaseOptions {
  /** The level of the theme that sets the size. */
  level: text.Level | Component.Size;
  size?: never;
}

interface SizeFontStringOptions extends FontStringBaseOptions {
  /** The size in pixels. */
  size: number;
  level?: never;
}

type FontStringOptions = LevelFontStringOptions | SizeFontStringOptions;

type FontThreshold = {
  weight: number;
  style?: "light" | "regular" | "medium" | "bold";
  value: string;
};

const thresholds: FontThreshold[] = [
  { weight: 200, style: "light", value: "Inter Two, sans-serif" },
  { weight: 300, value: "Inter Three, sans-serif" },
  { weight: 400, value: "Inter Four, sans-serif" },
  { weight: 500, value: "Inter Five, sans-serif" },
  { weight: 600, value: "Inter Six, sans-serif" },
  { weight: 700, value: "Inter Seven, sans-serif" },
  { weight: 800, value: "Inter Eight, sans-serif" },
  { weight: 900, style: "bold", value: "Inter Nine, sans-serif" },
];

const NUMERIC_FAMILY = "Inter Tabular, sans-serif";

const matchThreshold = (weight: text.Weight): FontThreshold | undefined =>
  thresholds.find((t, i) => {
    if (typeof weight !== "number") return t.style === weight;
    const next = thresholds[i + 1];
    return weight >= t.weight && (next == null || weight < next.weight);
  });

export const fontString = (
  theme: ThemeSpec,
  { level, size, weight, variant = "prose" }: FontStringOptions,
): string => {
  const { typography } = theme;
  let fmly = typography.family;
  if (variant === "code") fmly = typography.codeFamily;
  else if (variant === "numeric") fmly = NUMERIC_FAMILY;
  else if (weight != null) {
    // A weight that no pinned face covers keeps the theme's family.
    const threshold = matchThreshold(weight);
    if (threshold != null) fmly = threshold.value;
  }
  const px =
    size ??
    fontSize(
      theme,
      Component.isSize(level) ? Component.SIZE_TEXT_LEVELS[level] : level,
    );
  const sizePx = px.toFixed(1);
  const [family, serif] = fmly.split(", ");
  if (weight != null) return ` ${weight} ${sizePx}px ${family}, ${serif}`;
  return ` ${sizePx}px ${fmly}`;
};
