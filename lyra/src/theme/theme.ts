// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, text } from "@synnaxlabs/x";
import * as z from "zod";

const grayScaleZ = z.object({
  l0: color.colorZ,
  l1: color.colorZ,
  l2: color.colorZ,
  l3: color.colorZ,
  // Hover fill
  l4: color.colorZ,
  // Pressed fill
  l5: color.colorZ,
  // Subtle separator
  l6: color.colorZ,
  // Default control border
  l7: color.colorZ,
  // Strong border
  l8: color.colorZ,
  // Secondary text
  l9: color.colorZ,
  // Primary text
  l10: color.colorZ,
  // Emphatic text
  l11: color.colorZ,
});

type GrayScale = z.input<typeof grayScaleZ>;

export type Shade = 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11;

const setLightness = (color: color.HSLA, lightness: number): color.HSLA => [
  color[0],
  color[1],
  lightness,
  color[3],
];

const strictScaleZ = z.object({
  m2: color.colorZ,
  m1: color.colorZ,
  z: color.colorZ,
  p1: color.colorZ,
  p2: color.colorZ,
});

/** The elevation ladder. Each rung is a full box-shadow value. */
const shadowsZ = z.object({
  /** Sits in the layout. */
  lift: z.string(),
  /** Floats above the layout. */
  overlay: z.string(),
  /** Covers the layout behind a scrim. */
  modal: z.string(),
});

/** OKLCH bounds that keep a symbol's color legible on the theme's background. */
const symbolZ = z.object({
  /** The lightness that achromatic colors snap to. */
  lExtreme: z.number(),
  lMin: z.number(),
  lMax: z.number(),
  /** The chroma below which a color counts as achromatic. */
  cThresh: z.number(),
  /** Icons sit on fills up to gray-l5, so they get their own lightness bounds. */
  iconLMin: z.number(),
  iconLMax: z.number(),
});

const scaleZ = strictScaleZ.or(
  color.colorZ.transform((c) => {
    const hsla = color.hsla(c);
    return {
      m2: color.fromHSLA(setLightness(hsla, 40)),
      m1: color.fromHSLA(setLightness(hsla, 45)),
      z: c,
      p1: color.fromHSLA(setLightness(hsla, 55)),
      p2: color.fromHSLA(setLightness(hsla, 65)),
    } as const;
  }),
);

export const themeZ = z
  .object({
    name: z.string(),
    key: z.string(),
    /** True when the theme draws on a dark canvas. */
    dark: z.boolean().default(false),
    colors: z.object({
      border: color.colorZ,
      primary: scaleZ,
      gray: grayScaleZ,
      error: scaleZ,
      secondary: scaleZ,
      warning: scaleZ,
      white: color.colorZ,
      black: color.colorZ,
      text: color.colorZ,
      textInverted: color.colorZ,
      textOnPrimary: color.colorZ.optional(),
      textOnWarning: color.colorZ.optional(),
      primaryText: color.colorZ,
      errorText: color.colorZ,
      warningText: color.colorZ,
      /* Marks a value the program picks until a person sets one. */
      auto: color.colorZ,
      autoText: color.colorZ,
      logo: z.string(),
    }),
    sizes: z.object({
      base: z.number(),
      border: z.object({
        /* Radius steps are rem multiples of the base size, rounded to whole
           pixels on emission. Tiny is the theme's default radius. */
        radius: z.object({
          tiny: z.number(),
          small: z.number(),
          medium: z.number(),
          large: z.number(),
          huge: z.number(),
        }),
        thickWidth: z.number(),
      }),
      schematic: z.object({ elementStrokeWidth: z.number() }),
    }),
    typography: z.object({
      family: z.string(),
      codeFamily: z.string(),
      h1: text.specZ,
      h2: text.specZ,
      h3: text.specZ,
      h4: text.specZ,
      h5: text.specZ,
      p: text.specZ,
      small: text.specZ,
      tiny: text.specZ,
    }),
    shadows: shadowsZ,
    symbol: symbolZ,
  })
  .transform((theme) => {
    const { colors } = theme;
    const onScale = (scale: color.Color): color.Color =>
      color.pickByContrast(scale, colors.text, colors.textInverted);
    return {
      ...theme,
      colors: {
        ...colors,
        textOnPrimary: colors.textOnPrimary ?? onScale(colors.primary.z),
        textOnWarning: colors.textOnWarning ?? onScale(colors.warning.z),
      },
    };
  });

export type ThemeSpec = z.input<typeof themeZ>;
export type Theme = z.infer<typeof themeZ>;

const isVisible = (fill?: color.Crude): fill is color.Crude =>
  fill != null && color.opacity(fill) > 0;

const underText = ({ colors }: Theme, fill: color.Crude): color.Color =>
  color.over(fill, colors.gray.l0, color.opacity(fill));

/**
 * @returns the color of text on a fill: the given one, or the inverse of the theme when
 * that reads better.
 * @param fill - The fill behind the text. The theme shows through one that is not
 * opaque.
 */
export const textOn = (
  theme: Theme,
  text: color.Crude,
  fill?: color.Crude,
): color.Color =>
  isVisible(fill)
    ? color.pickByContrast(underText(theme, fill), text, theme.colors.gray.l0)
    : color.construct(text);

const MUTED_OPACITY = 0.7;

/** @returns the color of quiet text on a fill, such as units beside a number. */
export const mutedTextOn = (theme: Theme, fill?: color.Crude): color.Color => {
  const { l9, l11 } = theme.colors.gray;
  if (!isVisible(fill)) return l9;
  return color.over(textOn(theme, l11, fill), underText(theme, fill), MUTED_OPACITY);
};

/** A color with a value for each theme mode. */
export interface Pair {
  light: color.Crude;
  /** When absent, the dark value is the light value in the theme's symbol band. */
  dark?: color.Crude;
}

/**
 * @returns the color with its OKLCH lightness clamped into the theme's symbol band, so
 * it reads on the theme's background. Hue, chroma, and alpha stay.
 */
export const legible = (c: color.Crude, t: Theme): color.Color => {
  const { lMin, lMax, lExtreme, cThresh } = t.symbol;
  const [l, ch, h, a] = color.oklch(c);
  const gray = Math.min(1, Math.max(0, (cThresh - ch) / cThresh));
  const clamped = Math.min(lMax, Math.max(lMin, l)) * (1 - gray) + lExtreme * gray;
  return color.fromOKLCH([clamped, ch, h, a]);
};

/**
 * @returns the color that a symbol draws in: its own color as it reads on the theme's
 * background, or the theme's default for a symbol that has none.
 */
export const symbolColor = (t: Theme, own?: color.Crude): color.Color =>
  own == null ? t.colors.gray.l10 : legible(own, t);

/** @returns the value of the pair for the mode of the theme. */
export const resolve = (pair: Pair, t: Theme): color.Color => {
  if (!t.dark) return color.construct(pair.light);
  if (pair.dark != null) return color.construct(pair.dark);
  return legible(pair.light, t);
};

const fontFamily = '"Inter Variable", sans-serif';
const codeFontFamily = '"Geist Mono", monospace';
const baseSize: number = 6;

const PRIMARY = {
  m2: "#041B3D",
  m1: "#356fc5",
  z: "#3774D0",
  p1: "#5E94EE",
  p2: "#8AB8FF",
} as const;

const PRIMARY_HSLA = color.hsla(PRIMARY.z);

// Text on a 22% tint of the primary needs a darker blue than m1.
const LIGHT_PRIMARY = {
  ...PRIMARY,
  m2: color.fromHSLA(setLightness(PRIMARY_HSLA, 42)),
};

const ERROR_HSLA: color.HSLA = [357, 91, 55, 1];

const ERROR = {
  m2: color.fromHSLA(setLightness(ERROR_HSLA, 30)),
  m1: color.fromHSLA(setLightness(ERROR_HSLA, 40)),
  z: color.fromHSLA(ERROR_HSLA),
  p1: color.fromHSLA(setLightness(ERROR_HSLA, 65)),
  p2: color.fromHSLA(setLightness(ERROR_HSLA, 77)),
};

// Pure yellow only reads on dark surfaces; on light ones it washes out, and
// darkening it alone goes olive. The light ramp rotates toward amber instead.
const DARK_WARNING_HSLA: color.HSLA = [48, 90, 55, 1];
const LIGHT_WARNING_HSLA: color.HSLA = [38, 92, 46, 1];

const LIGHT_WARNING = {
  m2: color.fromHSLA(setLightness(LIGHT_WARNING_HSLA, 28)),
  m1: color.fromHSLA(setLightness(LIGHT_WARNING_HSLA, 36)),
  z: color.fromHSLA(LIGHT_WARNING_HSLA),
  p1: color.fromHSLA(setLightness(LIGHT_WARNING_HSLA, 54)),
  p2: color.fromHSLA(setLightness(LIGHT_WARNING_HSLA, 64)),
};

const DARK_WARNING = {
  m2: color.fromHSLA(setLightness(DARK_WARNING_HSLA, 30)),
  m1: color.fromHSLA(setLightness(DARK_WARNING_HSLA, 40)),
  z: color.fromHSLA(DARK_WARNING_HSLA),
  p1: color.fromHSLA(setLightness(DARK_WARNING_HSLA, 65)),
  p2: color.fromHSLA(setLightness(DARK_WARNING_HSLA, 75)),
};

// Both ramps are generated in OKLCH (hue 258, whisper chroma) with even
// perceptual steps inside each band. Bands never overlap: a component fill is
// always at least one step from any surface.
const LIGHT_SCALE = [
  "#FDFDFF", // l0 - app canvas
  "#F6F7F9", // l1 - raised surface
  "#EFF1F4", // l2 - elevated chrome
  "#E8EAED", // l3 - component rest fill
  "#DFE2E6", // l4 - hover fill
  "#D6D9DE", // l5 - pressed fill
  "#CCD0D5", // l6 - subtle separator
  "#BBBEC3", // l7 - default control border
  "#9EA2A7", // l8 - strong border
  "#63666C", // l9 - secondary text (AA on all surfaces)
  "#2E3034", // l10 - primary text
  "#07080A", // l11 - emphatic text
];

const lightGrayScale: GrayScale = Object.fromEntries(
  LIGHT_SCALE.map((color, index) => [`l${index}`, color]),
) as GrayScale;

const SYNNAX_BASE: ThemeSpec = {
  key: "synnaxBase",
  name: "Synnax Base",
  colors: {
    primary: LIGHT_PRIMARY,
    secondary: {
      m2: "#2D8F4E",
      m1: "#38B261",
      z: "#50C878",
      p1: "#73D393",
      p2: "#96DEAE",
    },
    gray: lightGrayScale,
    border: lightGrayScale.l6,
    error: ERROR,
    warning: LIGHT_WARNING,
    logo: "url(#synnax-linear-gradient)",
    white: "#FFFFFF",
    black: "#000000",
    text: lightGrayScale.l10,
    textInverted: lightGrayScale.l0,
    textOnPrimary: "#FFFFFF",
    // Text on a 15% tint of its own color takes a palette step that reads on the tint.
    primaryText: LIGHT_PRIMARY.m2,
    errorText: ERROR.m1,
    warningText: LIGHT_WARNING.m2,
    auto: "#635BFF",
    autoText: "#5048E5",
  },
  sizes: {
    base: baseSize,
    border: {
      radius: { tiny: 2 / 3, small: 1, medium: 1.5, large: 2, huge: 3 },
      thickWidth: 1,
    },
    schematic: { elementStrokeWidth: 2 },
  },
  typography: {
    family: fontFamily,
    codeFamily: codeFontFamily,
    h1: { size: 33 / baseSize, weight: 500, lineHeight: (33 * 1.5) / baseSize },
    h2: { size: 27 / baseSize, weight: 500, lineHeight: (27 * 1.5) / baseSize },
    h3: { size: 21 / baseSize, weight: 500, lineHeight: (21 * 1.5) / baseSize },
    h4: { size: 16 / baseSize, weight: 500, lineHeight: (16 * 1.5) / baseSize },
    h5: { size: 14 / baseSize, weight: 450, lineHeight: (14 * 1.5) / baseSize },
    p: { size: 13 / baseSize, weight: 400, lineHeight: 18 / baseSize },
    small: { size: 12 / baseSize, weight: 400, lineHeight: 16 / baseSize },
    tiny: { size: 11 / baseSize, weight: 400, lineHeight: 14 / baseSize },
  },
  shadows: {
    lift: "lch(0% 0 0deg / 4.4%) 0px 3px 9px, lch(0% 0 0deg / 4.4%) 0px 1px 1px",
    overlay:
      "lch(0% 0 0deg / 2%) 0px 1px 1px, lch(0% 0 0deg / 10%) 0px 4px 8px -4px, " +
      "lch(0% 0 0deg / 12%) 0px 16px 24px -8px",
    modal:
      "lch(0% 0 0deg / 8.8%) 0px 9px 48px, lch(0% 0 0deg / 11%) 0px 6px 24px, " +
      "lch(0% 0 0deg / 4.4%) 0px 1px 1px",
  },
  // Pale colors darken to read on the light background, and only near-pure grays snap
  // to black, since muddy darks already read as near-black.
  symbol: {
    lExtreme: 0,
    lMin: 0,
    lMax: 0.8,
    cThresh: 0.05,
    iconLMin: 0,
    iconLMax: 0.52,
  },
};

export const SYNNAX_LIGHT: ThemeSpec = Object.freeze({
  ...SYNNAX_BASE,
  key: "synnaxLight",
  name: "Synnax Light",
});

const DARK_SCALE = [
  "#040506", // l0 - app canvas
  "#0A0B0D", // l1 - raised surface
  "#111315", // l2 - elevated chrome
  "#191C20", // l3 - component rest fill
  "#23252A", // l4 - hover fill
  "#2C2F34", // l5 - pressed fill
  "#36393F", // l6 - subtle separator
  "#44484D", // l7 - default control border
  "#5D6166", // l8 - strong border
  "#A2A5A8", // l9 - secondary text (AA on all surfaces)
  "#CFD1D4", // l10 - primary text
  "#F1F2F3", // l11 - emphatic text
];

const DARK_GRAY_SCALE: GrayScale = Object.fromEntries(
  DARK_SCALE.map((color, index) => [`l${index}`, color]),
) as GrayScale;

export const SYNNAX_DARK: ThemeSpec = Object.freeze({
  ...SYNNAX_BASE,
  key: "synnaxDark",
  name: "Synnax Dark",
  dark: true,
  colors: {
    ...SYNNAX_BASE.colors,
    primary: PRIMARY,
    gray: DARK_GRAY_SCALE,
    warning: DARK_WARNING,
    logo: "var(--pluto-text-color)",
    border: DARK_GRAY_SCALE.l6,
    text: DARK_GRAY_SCALE.l10,
    textInverted: DARK_GRAY_SCALE.l0,
    primaryText: PRIMARY.p1,
    errorText: ERROR.p1,
    warningText: DARK_WARNING.z,
    autoText: "#8F89FF",
  },
  // A shadow needs more weight to read against a dark surface.
  shadows: {
    lift: "lch(0% 0 0deg / 18.8%) 0px 2px 5px, lch(0% 0 0deg / 18.8%) 0px 1px 1px",
    overlay:
      "lch(0% 0 0deg / 18.8%) 0px 3px 8px, lch(0% 0 0deg / 18.8%) 0px 2px 5px, " +
      "lch(0% 0 0deg / 18.8%) 0px 1px 1px",
    modal:
      "lch(0% 0 0deg / 32%) 0px 9px 48px, lch(0% 0 0deg / 28%) 0px 6px 24px, " +
      "lch(0% 0 0deg / 18.8%) 0px 1px 1px",
  },
  // Dark colors lift to read on the dark background, and muddy darks also snap to
  // white, since they vanish against it.
  symbol: {
    lExtreme: 1,
    lMin: 0.4,
    lMax: 1,
    cThresh: 0.09,
    iconLMin: 0.65,
    iconLMax: 1,
  },
});

export const SYNNAX_THEMES = { synnaxDark: SYNNAX_DARK, synnaxLight: SYNNAX_LIGHT };
