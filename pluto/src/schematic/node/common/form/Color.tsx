// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color as xcolor, deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import type { ColorFallback } from "@/schematic/node/spec";

const path = deep.path<{ fillColor?: color.Ref }>();

/** @returns the theme color a symbol draws in while it has no color of its own. */
export const defaultFallback = (t: theme.Theme): xcolor.Color => theme.symbolColor(t);

/** @returns the theme color text on a symbol draws in while its color is absent. */
export const textFallback = (t: theme.Theme): xcolor.Color => t.colors.gray.l11;

/** @returns the fill interactive symbols paint while their fill color is absent. */
export const primaryFallback = (t: theme.Theme): xcolor.Color => t.colors.primary.z;

export interface ColorFieldProps extends Omit<Color.FieldProps, "fallback"> {
  /** The color the symbol paints while the field is absent. */
  fallback?: ColorFallback;
}

/** Edits an optional symbol color that may name a color from the library. */
export const ColorField = ({
  fallback = defaultFallback,
  ...rest
}: ColorFieldProps): ReactElement => {
  const t = Theming.use();
  const series = Color.useSeriesValues();
  return <Color.Field fallback={fallback(t, series)} {...rest} />;
};

/** @returns no fill, the fill most symbols paint while their fill color is absent. */
export const noFillFallback: ColorFallback = () => xcolor.TRANSPARENT;

export interface FillFieldProps extends Omit<ColorFieldProps, "path"> {}

/** Edits the fill color of the symbol in the form. The fallback defaults to no fill. */
export const FillField = ({
  label = "Fill",
  fallback = noFillFallback,
  ...rest
}: FillFieldProps): ReactElement => (
  <ColorField path={path.fillColor} label={label} fallback={fallback} {...rest} />
);
