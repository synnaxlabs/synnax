// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, query, type text } from "@synnaxlabs/client";
import type { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { color as xcolor } from "@synnaxlabs/x";

import { Color } from "@/color";
import { Synnax } from "@/synnax";
import { text as aetherText } from "@/text/aether";
import { useResultAmong, useResultList } from "@/text/queries";

const ALL = {};

/** The style and the color that an item stores for its text. */
export interface StyledConfig {
  textStyle: text.Ref;
  /** The color of the item itself. Absent, its style picks the color. */
  textColor?: color.Ref;
}

/** A pick of a style, or of a size, a weight, or both in place of a style. */
export type Change =
  { type: "named"; key: text.Key } | { type: "fixed"; size?: number; weight?: number };

const lookOf = (
  ref: text.Ref,
  style: text.Style | undefined,
  color: xcolor.Color | undefined,
): aetherText.Look => {
  const { size, weight } = ref.type === "fixed" ? ref : (style ?? aetherText.UNLOADED);
  return color == null ? { size, weight } : { size, weight, color };
};

/**
 * Resolves what an item stores to how its text draws. The color of the item wins over
 * the color of its style. A style that is not loaded draws as normal text, so a value
 * is never hidden. The caller re-renders only when the style or the color changes.
 */
export const useLook = (ref: text.Ref, itemColor?: color.Ref): aetherText.Look => {
  const keys = ref.type === "named" ? [ref.key] : [];
  const style = useResultAmong({ keys }).data?.at(0);
  const [color] = Color.useValues([itemColor ?? style?.color]);
  return lookOf(ref, style, color);
};

const useStyleOf = (): ((ref: text.Ref) => text.Style | undefined) => {
  const { data } = useResultList(ALL);
  const styles = new Map(data?.map((s) => [s.key, s]));
  return (ref) => (ref.type === "named" ? styles.get(ref.key) : undefined);
};

/** Resolves what an item stores to how its text draws. */
export type Resolve = (ref: text.Ref, itemColor?: color.Ref) => aetherText.Look;

/**
 * Returns a function that resolves what an item stores to how its text draws, as
 * {@link useLook} does. The caller re-renders when any style or color changes.
 */
export const useResolve = (): Resolve => {
  const styleOf = useStyleOf();
  const resolveColor = Color.useResolve();
  return (ref, itemColor) => {
    const style = styleOf(ref);
    return lookOf(ref, style, resolveColor(itemColor ?? style?.color));
  };
};

// Reads the style as the client holds it at the time of the call.
const useReadStyle = (): ((ref: text.Ref) => text.Style | undefined) => {
  const client = Synnax.use();
  return (ref) => {
    if (client == null || ref.type === "fixed") return undefined;
    const style = client.textStyles.watch(ref.key).getCached();
    return query.isLive(style) ? style : undefined;
  };
};

/**
 * Returns a function that reads the size and the weight that a text draws at the time
 * of the call, or undefined while its style is not loaded. The caller does not
 * re-render when a style changes.
 */
export const useRead = (): ((
  ref: text.Ref,
) => Pick<text.FixedRef, "size" | "weight"> | undefined) => {
  const readStyle = useReadStyle();
  return (ref) => (ref.type === "fixed" ? ref : readStyle(ref));
};

/**
 * Returns a function that applies a pick to an item. A size or a weight takes the item
 * off its style. The item keeps the rest of its look, so a color that only the style
 * gave becomes the color of the item.
 */
export const useApply = (): (<C extends StyledConfig>(
  config: C,
  change: Change,
) => C) => {
  const readStyle = useReadStyle();
  return (config, change) => {
    if (change.type === "named") return { ...config, textStyle: change };
    const style = readStyle(config.textStyle);
    const { size, weight } = lookOf(config.textStyle, style, undefined);
    const textStyle: text.Ref = {
      type: "fixed",
      size: change.size ?? size,
      weight: change.weight ?? weight,
    };
    if (config.textColor != null || style?.color == null)
      return { ...config, textStyle };
    return { ...config, textStyle, textColor: style.color };
  };
};

export interface PageProps extends Pick<Text.TextProps, "weight" | "color" | "style"> {}

/**
 * Returns the props that draw a Lyra text in the look, at the line height that the
 * theme gives its size, in whole pixels as the CSS of the theme rounds it.
 */
export const usePageProps = ({ size, weight, color }: aetherText.Look): PageProps => {
  const lineHeight = Math.round(theme.lineHeight(Theming.use(), size));
  return {
    weight,
    color,
    style: { fontSize: `${size}px`, lineHeight: `${lineHeight}px` },
  };
};
