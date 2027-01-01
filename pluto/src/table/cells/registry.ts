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
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import { Text, type VariantProps } from "@/table/cells/Cells";
import {
  ButtonForm,
  SelectForm,
  SetpointForm,
  SettableForm,
} from "@/table/cells/ControlForms";
import {
  Button,
  CONTROL_NAMES,
  MIN_WIDTHS,
  Select,
  Setpoint,
  SETPOINT_WIDTHS,
  Switch,
} from "@/table/cells/Controls";
import { type FormProps, ReadoutForm, TextForm } from "@/table/cells/Forms";
import { Readout } from "@/table/cells/Readout";

export const variantZ = table.cellConfigTypeZ;
export type Variant = table.CellConfigType;

export const configZ = table.cellConfigZ;
export type Config = table.CellConfig;
export type ConfigOf<V extends Variant> = Extract<Config, { variant: V }>;
// A field that some type of cell has.
type Field = { [V in Variant]: keyof ConfigOf<V> }[Variant];

export interface Spec<V extends Variant = Variant> {
  name: string;
  Icon: Icon.FC;
  Form: FC<FormProps>;
  Content: FC<VariantProps<ConfigOf<V>>>;
  /** @returns the least width in px of a column that shows every part of the cell. */
  minWidth?: (config: ConfigOf<V>) => number;
  /** Whether the cell can align its content. A control fills its cell instead. */
  alignable?: boolean;
  schema: z.ZodType<ConfigOf<V>>;
}

/** The spec of each type of cell, in the order that a list shows them. */
export const REGISTRY: { [V in Variant]: Spec<V> } = {
  text: {
    name: "Text",
    Icon: Icon.Text,
    Form: TextForm,
    Content: Text,
    alignable: true,
    schema: table.CELL_CONFIG_SCHEMAS.text,
  },
  readout: {
    name: "Readout",
    Icon: Icon.Channel,
    Form: ReadoutForm,
    Content: Readout,
    alignable: true,
    schema: table.CELL_CONFIG_SCHEMAS.readout,
  },
  button: {
    name: CONTROL_NAMES.button,
    Icon: Icon.Click,
    Form: ButtonForm,
    Content: Button,
    minWidth: () => MIN_WIDTHS.button,
    schema: table.CELL_CONFIG_SCHEMAS.button,
  },
  switch: {
    name: CONTROL_NAMES.switch,
    Icon: Icon.Boolean,
    Form: SettableForm,
    Content: Switch,
    minWidth: () => MIN_WIDTHS.switch,
    schema: table.CELL_CONFIG_SCHEMAS.switch,
  },
  setpoint: {
    name: CONTROL_NAMES.setpoint,
    Icon: Icon.Sliders,
    Form: SetpointForm,
    Content: Setpoint,
    minWidth: ({ level }) => SETPOINT_WIDTHS[level].state,
    schema: table.CELL_CONFIG_SCHEMAS.setpoint,
  },
  select: {
    name: CONTROL_NAMES.select,
    Icon: Icon.Enumeration,
    Form: SelectForm,
    Content: Select,
    minWidth: () => MIN_WIDTHS.select,
    schema: table.CELL_CONFIG_SCHEMAS.select,
  },
};

export const resolveSpec = (variant: string): Spec => {
  const spec = REGISTRY[variant as Variant];
  if (spec == null)
    throw new NotFoundError(`Table cell with variant ${variant} not found`);
  return spec as Spec;
};

/**
 * @returns the least width in px of a column that shows every part of a cell, or 0 for
 * a type that needs none.
 */
export const minWidthOf = (config: Config): number =>
  resolveSpec(config.variant).minWidth?.(config) ?? 0;

/**
 * defaultConfig returns the default configuration for a cell variant, derived by
 * parsing the variant's schema with its declared field defaults. The renderer fills in
 * a text color that the schema leaves absent.
 */
export const defaultConfig = <V extends Variant>(variant: V): ConfigOf<V> =>
  REGISTRY[variant].schema.parse({ variant });

/**
 * @returns whether a cell must stay on the page while it is out of view. A control
 * holds the control of its channel for the table, and a value that waits to be sent. A
 * sparkline and an average hold the samples that they are made of. While nobody edits,
 * each readout tells the table when its reading is no good, so all of them stay.
 */
export const staysMounted = (config: Config, editable: boolean): boolean => {
  if (config.variant === "text") return false;
  if (config.variant !== "readout" || !editable) return true;
  return config.rollingAverage > 1 || config.sparkline.visible;
};

/**
 * @returns the config with each channel changed. The slot names where the config holds
 * the channel. A sparkline drops a channel that changes to 0.
 */
export const mapChannels = (
  config: Config,
  change: (key: channel.Key, slot: string) => channel.Key,
): Config => {
  switch (config.variant) {
    case "text":
      return config;
    case "readout":
      return {
        ...config,
        channel: change(config.channel, "channel"),
        sparkline: {
          ...config.sparkline,
          channels: config.sparkline.channels
            .map((key, i) => change(key, `sparkline.${i}`))
            .filter((key) => key !== 0),
        },
      };
    case "button":
      return {
        ...config,
        commandChannel: change(config.commandChannel, "commandChannel"),
      };
    default:
      return {
        ...config,
        stateChannel: change(config.stateChannel, "stateChannel"),
        commandChannel: change(config.commandChannel, "commandChannel"),
      };
  }
};

/** @returns the channel in each slot of the config. An empty slot has 0. */
export const channelsOf = (config: Config): Map<string, channel.Key> => {
  const channels = new Map<string, channel.Key>();
  mapChannels(config, (key, slot) => {
    channels.set(slot, key);
    return key;
  });
  return channels;
};

/** @returns the text that the cell itself holds, or null for a type that has none. */
export const textOf = (config: Config): string | null => {
  switch (config.variant) {
    case "text":
      return config.value;
    case "button":
      return config.label;
    default:
      return null;
  }
};

/** @returns the config with the text, for a type that has one. */
export const setText = (config: Config, text: string): Config => {
  switch (config.variant) {
    case "text":
      return { ...config, value: text };
    case "button":
      return { ...config, label: text };
    default:
      return config;
  }
};

/**
 * @returns the config with no channel and no text, so a new cell can take the look and
 * the settings of another.
 */
export const clearContent = (config: Config): Config =>
  setText(
    mapChannels(config, () => 0),
    "",
  );

// The settings that describe the values of one channel.
const CHANNEL_FACTS: ReadonlySet<string> = new Set<Field>([
  "units",
  "redline",
  "enumeration",
]);

/** @returns the config without the settings that describe the values of one channel. */
export const clearChannelFacts = (config: Config): Config => {
  const kept = Object.entries(config).filter(([k]) => !CHANNEL_FACTS.has(k));
  return deep.overrideValidItems(
    defaultConfig(config.variant),
    Object.fromEntries(kept),
    REGISTRY[config.variant].schema as z.ZodType<Config>,
  );
};

/** @returns whether a cell has no channel and no text. Its settings do not count. */
export const isEmpty = (config: Config): boolean =>
  deep.equal(config, clearContent(config));

/**
 * @returns the config of a cell after a change to another variant. A field that both
 * variants have keeps its value, but a cell on the text style that its variant starts
 * with moves to the one that the new variant starts with. The channel that a readout
 * shows and the channel that reports the state of a control carry over to each other.
 * No channel that a cell only reads becomes one that it sends commands to.
 */
export const changeConfig = <V extends Variant>(
  config: Config,
  variant: V,
): ConfigOf<V> => {
  const from: record.Unknown = { ...config };
  if ("channel" in config) from.stateChannel = config.channel;
  if ("stateChannel" in config) from.channel = config.stateChannel;
  const start: record.Unknown = { ...defaultConfig(config.variant) };
  if (deep.equal(from.textStyle, start.textStyle)) delete from.textStyle;
  return deep.overrideValidItems(
    defaultConfig(variant),
    from,
    REGISTRY[variant].schema,
  );
};

// The fields that hold what a person put into a cell, with the words for them.
const CONTENT = new Map<Field, string>([
  ["value", "text"],
  ["label", "label"],
  ["channel", "channel"],
  ["stateChannel", "state channel"],
  ["commandChannel", "command channel"],
  ["enumeration", "enumeration"],
  ["units", "units"],
  ["redline", "redline"],
  ["sparkline", "sparkline"],
]);

// filledIn returns the fields that a person put something into.
const filledIn = (config: Config): Field[] => {
  const held: record.Unknown = { ...config };
  const empty: record.Unknown = { ...defaultConfig(config.variant) };
  return [...CONTENT.keys()].filter((field) => !deep.equal(held[field], empty[field]));
};

const wordsFor = (fields: Field[]): string[] =>
  fields.flatMap((field) => CONTENT.get(field) ?? []);

/** @returns the words for all that a person put into a cell. */
export const contentOf = (config: Config): string[] => wordsFor(filledIn(config));

/** @returns the words for what a cell loses in a change to another variant. */
export const lossesOf = (config: Config, variant: Variant): string[] => {
  const after = changeConfig(config, variant);
  // The channel that a readout shows and the state of a control become each other.
  const reads = "channel" in after || "stateChannel" in after;
  return wordsFor(
    filledIn(config).filter((field) => {
      if (reads && (field === "channel" || field === "stateChannel")) return false;
      return !(field in after);
    }),
  );
};
