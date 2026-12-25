// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, NotFoundError, table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Theming } from "@synnaxlabs/lyra/theming";
import { type color, deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import { type CellProps, Text } from "@/table/cells/Cells";
import {
  ButtonForm,
  SelectForm,
  SetpointForm,
  SwitchForm,
} from "@/table/cells/ControlForms";
import {
  Button,
  CONTROL_NAMES,
  MIN_WIDTHS,
  Select,
  Setpoint,
  Switch,
} from "@/table/cells/Controls";
import {
  colorFallbacks,
  controlColorFallback,
  type FormProps,
  ReadoutForm,
  TextForm,
} from "@/table/cells/Forms";
import { Readout } from "@/table/cells/Readout";

export const variantZ = table.cellConfigTypeZ;
export type Variant = table.CellConfigType;

export const configZ = table.cellConfigZ;
export type Config = table.CellConfig;
export type ConfigOf<V extends Variant> = Extract<Config, { variant: V }>;

export interface Spec<V extends Variant = Variant> {
  key: V;
  name: string;
  Icon: Icon.FC;
  Form: FC<FormProps>;
  Cell: FC<CellProps<ConfigOf<V>>>;
  /** The least width in px of a column that shows every part of the cell. */
  minWidth?: number;
  schema: z.ZodType<ConfigOf<V>>;
}

const readout: Spec<"readout"> = {
  key: "readout",
  name: "Readout",
  Icon: Icon.Channel,
  Form: ReadoutForm,
  Cell: Readout,
  schema: table.CELL_CONFIG_SCHEMAS.readout,
};

const text: Spec<"text"> = {
  key: "text",
  name: "Text",
  Icon: Icon.Text,
  Form: TextForm,
  Cell: Text,
  schema: table.CELL_CONFIG_SCHEMAS.text,
};

const button: Spec<"button"> = {
  key: "button",
  name: CONTROL_NAMES.button,
  Icon: Icon.Click,
  Form: ButtonForm,
  minWidth: MIN_WIDTHS.button,
  Cell: Button,
  schema: table.CELL_CONFIG_SCHEMAS.button,
};

const switch_: Spec<"switch"> = {
  key: "switch",
  name: CONTROL_NAMES.switch,
  Icon: Icon.Boolean,
  Form: SwitchForm,
  minWidth: MIN_WIDTHS.switch,
  Cell: Switch,
  schema: table.CELL_CONFIG_SCHEMAS.switch,
};

const setpoint: Spec<"setpoint"> = {
  key: "setpoint",
  name: CONTROL_NAMES.setpoint,
  Icon: Icon.Sliders,
  Form: SetpointForm,
  minWidth: MIN_WIDTHS.setpoint,
  Cell: Setpoint,
  schema: table.CELL_CONFIG_SCHEMAS.setpoint,
};

const select: Spec<"select"> = {
  key: "select",
  name: CONTROL_NAMES.select,
  Icon: Icon.Enumeration,
  Form: SelectForm,
  minWidth: MIN_WIDTHS.select,
  Cell: Select,
  schema: table.CELL_CONFIG_SCHEMAS.select,
};

export const REGISTRY = {
  text,
  readout,
  button,
  switch: switch_,
  setpoint,
  select,
} as const satisfies {
  [V in Variant]: Spec<V>;
};

export const resolveSpec = (variant: string): Spec => {
  const spec = REGISTRY[variant as Variant];
  if (spec == null)
    throw new NotFoundError(`Table cell with variant ${variant} not found`);
  return spec as Spec;
};

/**
 * defaultConfig returns the default configuration for a cell variant, derived
 * by parsing the variant's schema with its declared field defaults. Fields
 * left absent by the schema (the theme-resolved text and staleness colors) are
 * filled in by the renderer at draw time.
 */
export const defaultConfig = <V extends Variant>(variant: V): ConfigOf<V> =>
  REGISTRY[variant].schema.parse({ variant }) as ConfigOf<V>;

const isControl = (variant: Variant): boolean => variant in CONTROL_NAMES;

/** @returns the fill a cell paints while its fill color is absent. */
export const fillFallback = ({ variant }: Config, theme: Theming.Theme): color.Color =>
  isControl(variant) ? controlColorFallback(theme) : colorFallbacks.fillColor();

/**
 * @returns the config of a cell after a change to another variant. A field that both
 * variants have keeps its value. The channel that a readout shows and the channel that
 * reports the state of a control carry over to each other. No channel that a cell only
 * reads becomes one that it sends commands to.
 */
export const changeConfig = <V extends Variant>(
  config: Config,
  variant: V,
): ConfigOf<V> => {
  const from: record.Unknown = { ...config };
  if ("channel" in config) from.stateChannel = config.channel;
  if ("stateChannel" in config) from.channel = config.stateChannel;
  // The fill of a control is its own color, and any other fill is behind the content.
  if (isControl(config.variant) !== isControl(variant)) delete from.fillColor;
  return deep.overrideValidItems(
    defaultConfig(variant),
    from,
    REGISTRY[variant].schema as z.ZodType<ConfigOf<V>>,
  );
};

/** @returns whether a cell of the variant can take a dropped channel. */
export const isDroppable = (variant: Variant): boolean => variant !== "button";

/**
 * @returns the config of a cell after a channel drops on it, or null when the cell
 * cannot take one. The channel becomes the one that a readout shows, or the one that
 * reports the state of a control, and a text cell becomes a readout. It never becomes
 * one that the cell sends commands to.
 */
export const dropChannel = (config: Config, key: channel.Key): Config | null => {
  if (!isDroppable(config.variant)) return null;
  if ("stateChannel" in config) return { ...config, stateChannel: key };
  if (config.variant === "readout") return { ...config, channel: key };
  return { ...changeConfig(config, "readout"), channel: key };
};
