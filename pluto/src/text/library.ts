// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, text } from "@synnaxlabs/client";
import type { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";

import { Color } from "@/color";
import { text as aetherText } from "@/text/aether";
import { useResultAmong } from "@/text/queries";

/**
 * Resolves what an item stores to how its text draws. The color of the item wins over
 * the color of its style. A style that is not loaded draws as normal text, so a value
 * is never hidden. The caller re-renders only when the style or the color changes.
 */
export const useLook = (ref: text.Ref, itemColor?: color.Ref): aetherText.Look => {
  const keys = ref.type === "named" ? [ref.key] : [];
  const style = useResultAmong({ keys }).data?.at(0);
  const [color] = Color.useValues([itemColor ?? style?.color]);
  const { size, weight } = ref.type === "fixed" ? ref : (style ?? aetherText.UNLOADED);
  return color == null ? { size, weight } : { size, weight, color };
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
