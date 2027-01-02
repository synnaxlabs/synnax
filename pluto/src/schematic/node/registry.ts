// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, NotFoundError, schematic } from "@synnaxlabs/client";
import { deep, type location, record, unique } from "@synnaxlabs/x";
import type { z } from "zod";

import type { Keepout } from "@/schematic/keepout";
import {
  BUILTINS,
  definitionOf,
  DEFINITIONS,
  dropUnusedSettings,
  ownsEnds,
} from "@/schematic/node/builtins";
import { Control } from "@/schematic/node/common/control";
import type { Custom } from "@/schematic/node/common/custom";
import { Handle } from "@/schematic/node/common/handle";
import { Label } from "@/schematic/node/common/label";
import { Places } from "@/schematic/node/common/places";
import { General } from "@/schematic/node/general";
import { GroupBox } from "@/schematic/node/groupBox";
import type { Routing, Spec } from "@/schematic/node/spec";
import {
  readoutShown,
  readoutState,
  showReadout,
} from "@/schematic/node/symbol/readoutState";
import { SYMBOL_VARIANT, symbolSpec } from "@/schematic/node/symbol/spec";
import { Vessels } from "@/schematic/node/vessels";
import { Tank } from "@/schematic/node/vessels/tank";
import { Command } from "@/vis/command";

export const REGISTRY = {
  ...General.REGISTRY,
  ...Vessels.REGISTRY,
  group_box: GroupBox.spec,
  symbol: symbolSpec,
} as const satisfies Record<schematic.NodeConfigType, unknown>;

export const variantZ = schematic.nodeConfigTypeZ;
export type Variant = schematic.NodeConfigType;

export const configZ = schematic.nodeConfigZ;
export type Config = schematic.NodeConfig;
export type ConfigOf<V extends Variant> = Extract<Config, { variant: V }>;

/**
 * Input is the schema input for a variant: its discriminator plus its fields, of which
 * those with a schema default are optional and the rest required.
 */
export type Input<V extends Variant> = { variant: V } & Omit<
  Extract<z.input<typeof configZ>, { variant: V }>,
  "variant"
>;

export const resolveSpec = (variant: string): Spec => {
  const spec = REGISTRY[variant as Variant];
  if (spec == null) throw new NotFoundError(`Symbol with variant ${variant} not found`);
  return spec as Spec;
};

/** Whether the config belongs to a node variant rather than an edge. */
export const isConfig = (config: schematic.ElementConfig): config is Config =>
  config.variant in REGISTRY;

/**
 * Builds a fresh config from the schema input. Every unset value comes from the
 * schema, except the value field, which takes the spec's value unless the input sets
 * it.
 * @param input - The variant plus any fields to set on top of the schema defaults.
 * @throws {NotFoundError} if no spec is registered for the variant.
 */
export const createConfig = <V extends Variant>(input: Input<V>): ConfigOf<V> => {
  const config = configZ.parse(input) as ConfigOf<V>;
  const spec = resolveSpec(input.variant);
  if ("value" in config && spec.value != null && !("value" in input))
    config.value = spec.value;
  return config;
};

/**
 * @returns the key of the symbol the config draws: the key of a custom symbol, or the
 * name of a built-in one.
 */
export const symbolKey = (config: Config): string => {
  if (config.variant !== SYMBOL_VARIANT) return config.variant;
  return config.spec.type === "builtin" ? config.spec.name : config.spec.key;
};

/**
 * @returns the channels that the symbol the config draws reads its values from, with no
 * duplicates. The channels it only writes commands to are left out.
 */
export const channelsOf = (config: Config): channel.Key[] => {
  const keys: channel.Key[] = [];
  if ("channel" in config) keys.push(config.channel);
  if ("targetChannel" in config) keys.push(config.targetChannel);
  if ("stateChannel" in config) keys.push(config.stateChannel);
  if (config.variant === SYMBOL_VARIANT)
    for (const { source } of config.states)
      if (source?.type === "channel" && source.key != null) keys.push(source.key);
  return unique.unique(keys.filter((key) => key !== 0));
};

/** @returns the channels that the symbol the config draws writes commands to. */
export const commandChannelsOf = (config: Config): channel.Key[] => {
  if (config.variant !== SYMBOL_VARIANT)
    return "commandChannel" in config ? [config.commandChannel] : [];
  return [
    ...config.states.flatMap(({ source }) =>
      source?.type === "channel" && source.command != null ? [source.command] : [],
    ),
    ...config.commands.map((c) => c.channel),
  ];
};

/**
 * @returns the name that a new node with the config takes, or undefined for a custom
 * symbol whose name is not given.
 * @param customName - The name of the custom symbol that the config draws.
 */
export const defaultName = (
  config: Config,
  customName?: string,
): string | undefined => {
  if (config.variant !== SYMBOL_VARIANT) {
    const spec = resolveSpec(config.variant);
    return spec.defaultName ?? spec.name;
  }
  return config.spec.type === "builtin" ? builtinLabel(config.spec.name) : customName;
};

/**
 * @returns the name of a node once it draws another symbol. A name that is still the
 * default of the old symbol becomes the default of the new one.
 */
export const followName = (name: string, from?: string, to?: string): string =>
  name === from && to != null ? to : name;

/**
 * @returns the name that a new node of the built-in symbol takes, or undefined if no
 * built-in has the name.
 */
export const builtinLabel = (name: string): string | undefined => {
  const definition = DEFINITIONS.get(name);
  return definition?.label ?? definition?.name;
};

/**
 * @returns the name that the symbols toolbar gives the built-in symbol, or undefined if
 * no built-in has the name.
 */
export const builtinName = (name: string): string | undefined =>
  DEFINITIONS.get(name)?.name;

/** Slot names the channel a node reads its state from, or writes its commands to. */
export type Slot = "state" | "command";

/** Slots holds the channel in each slot of a node. */
export type Slots = Partial<Record<Slot, channel.Key>>;

/** The states and commands of a symbol, which say where its slots bind. */
export type Bindable = Pick<schematic.symbol.Spec, "states" | "commands">;

const nonZero = (key: channel.Key | undefined): channel.Key | undefined =>
  key === 0 ? undefined : key;

/**
 * @returns the channels in the slots of the config. A symbol node keeps them in the
 * source of the binding of the first state of spec, its symbol, or with no spec, of its
 * first binding that reads a channel. The command slot of every other node is its
 * command channel, and the state slot is its channel or its state channel.
 */
export const slotChannelsOf = (config: Config, spec?: Bindable): Slots => {
  if (config.variant === SYMBOL_VARIANT) {
    const first = spec?.states[0]?.key;
    const binding =
      spec == null
        ? config.states.find((b) => b.source?.type === "channel")
        : config.states.find((b) => b.key === first);
    const source = binding?.source;
    return source?.type === "channel"
      ? { state: source.key, command: source.command }
      : {};
  }
  return {
    state: nonZero(
      "channel" in config
        ? config.channel
        : "stateChannel" in config
          ? config.stateChannel
          : undefined,
    ),
    command: nonZero("commandChannel" in config ? config.commandChannel : undefined),
  };
};

/**
 * @returns the slots that the config has. A symbol node has slots only for the first
 * state of spec, its symbol, and has a command slot only when a command of spec writes
 * to that state.
 */
export const slotsIn = (config: Config, spec?: Bindable): Slot[] => {
  if (config.variant === SYMBOL_VARIANT) {
    const state = spec?.states[0]?.key;
    if (state == null) return [];
    return spec?.commands.some((c) => c.state === state) === true
      ? ["state", "command"]
      : ["state"];
  }
  const slots: Slot[] = [];
  if ("channel" in config || "stateChannel" in config) slots.push("state");
  if ("commandChannel" in config) slots.push("command");
  return slots;
};

/**
 * @returns the config with each slot that slots names bound to its channel. A slot
 * that the config lacks stays out, and the other slots keep their channels. A bound
 * command enables a setpoint, an input, or a select.
 * @param spec - The symbol of a symbol node, whose first state the slots bind.
 */
export const bind = <C extends Config>(config: C, slots: Slots, spec?: Bindable): C => {
  const room = new Set(slotsIn(config, spec));
  const state = room.has("state") ? slots.state : undefined;
  const command = room.has("command") ? slots.command : undefined;
  if (state == null && command == null) return config;
  if (config.variant === SYMBOL_VARIANT) {
    const key = spec?.states[0]?.key ?? "";
    const binding =
      config.states.find((b) => b.key === key) ??
      schematic.stateBindingZ.parse({ key });
    const prev = binding.source?.type === "channel" ? binding.source : undefined;
    const source: schematic.ChannelSource = {
      type: "channel",
      key: state ?? prev?.key,
      command: command ?? prev?.command,
    };
    const next = { ...binding, source };
    const states = config.states.some((b) => b.key === key)
      ? config.states.map((b) => (b.key === key ? next : b))
      : [...config.states, next];
    return { ...config, states };
  }
  const next: Record<string, unknown> = { ...config };
  if (state != null) next["channel" in config ? "channel" : "stateChannel"] = state;
  if (command == null) return next as C;
  return Command.withChannel(next as { commandChannel: channel.Key }, command) as C;
};

/**
 * Changes the config to the variant the input names. Each field the new variant
 * accepts keeps its value, except the symbol that the config draws. Each channel in a
 * slot of the config moves to the same slot of the new config when that slot is empty.
 * Each item around the symbol keeps its side of the screen.
 * @param config - The config to change.
 * @param input - The variant to change to, plus any fields to set on top.
 * @param spec - The symbol of a new symbol node. The node drops the bindings that it
 * orphans, and its first state takes the slots.
 * @throws {NotFoundError} if no spec is registered for the variant.
 */
export const changeConfig = <V extends Variant>(
  config: Config,
  input: Input<V>,
  spec?: Bindable,
): ConfigOf<V> => {
  const from = record.omit(config as record.Unknown, "spec");
  // A readout names samples in the unit of its channel, and a select in its own.
  if (input.variant === "select" && config.variant === "readout" && config.enumeration)
    delete from.units;
  const fields: Config = deep.overrideValidItems(
    createConfig(input),
    from,
    schematic.NODE_CONFIG_SCHEMAS[input.variant],
  );
  if (fields.variant === SYMBOL_VARIANT) dropUnusedSettings(fields);
  // Items keep their side of the screen when only one of the two bodies turns.
  if ("places" in config && "places" in fields)
    fields.places = Places.reframe(
      config.places,
      Places.frameOf(config),
      Places.frameOf(fields),
    );
  const next =
    fields.variant === SYMBOL_VARIANT && spec != null
      ? schematic.dropOrphans(fields, spec.states, spec.commands)
      : fields;
  const held = new Set([...channelsOf(next), ...commandChannelsOf(next)]);
  const kept = slotChannelsOf(next, spec);
  const moved = slotChannelsOf(config);
  const carry = (slot: Slot): channel.Key | undefined => {
    const key = moved[slot];
    return kept[slot] ?? (key == null || held.has(key) ? undefined : key);
  };
  // Each step keeps the variant of the input.
  return bind(
    next,
    { state: carry("state"), command: carry("command") },
    spec,
  ) as ConfigOf<V>;
};

/** Inside says whether a node starts its label inside its drawing, as an instrument
 * bubble does, and which items it can hold there. */
interface Inside {
  starts: boolean;
  holds: Places.Inside;
}

/**
 * insideOf returns whether the node that the config draws starts its label inside its
 * drawing, as a built-in instrument bubble does, and which items it can hold there, as
 * a tank holds its label and its readout.
 */
export const insideOf = (config: Config): Inside => {
  if (config.variant !== SYMBOL_VARIANT)
    return { starts: false, holds: resolveSpec(config.variant).inside ?? [] };
  const starts = definitionOf(config.spec)?.labelInside === true;
  return { starts, holds: starts ? ["label"] : [] };
};

/** @returns the side of the screen that the node shows a scale on, if it shows one
 * beside its drawing. */
export const scaleSideOf = (config: Config): location.X | undefined =>
  config.variant === "tank" && Tank.showsScale(config) ? config.scaleSide : undefined;

const labelStart = (config: Config): location.Location =>
  insideOf(config).starts ? "center" : "top";

/** A config of a node that has a label. */
export type LabeledNodeConfig = Extract<Config, schematic.LabeledConfig>;

/** @returns whether the node that the config draws has a label. */
export const isLabeled = (config: Config): config is LabeledNodeConfig =>
  "label" in config && "places" in config;

/** @returns the side of the screen that the label of the node sits on. */
export const labelSide = (config: LabeledNodeConfig): location.Location =>
  Places.sideOf(config, "label", labelStart(config), insideOf(config).holds);

/** @returns the places of the node with its label on a side of the screen. */
export const moveLabel = (
  config: LabeledNodeConfig,
  side: location.Location,
): schematic.Places =>
  Places.move(config.places, Places.frameOf(config), "label", side, labelStart(config));

/**
 * @returns the side of the screen that a person placed the control icon of the node on,
 * or undefined while the icon floats.
 */
export const iconSideOf = (config: Config): location.Outer | undefined => {
  if (!("places" in config)) return undefined;
  const side = Places.sideOf(config, "control", "center");
  return side === "center" ? undefined : side;
};

/** @returns whether the config draws a junction, where lines meet at the center. */
export const isJunction = (
  config?: schematic.ElementConfig,
): config is schematic.SymbolNodeConfig =>
  config?.variant === SYMBOL_VARIANT && definitionOf(config.spec)?.junction != null;

/** @returns whether the junction that the config draws joins its last two pipes into
 * one when the rest go, as a T, a cross, or an olet tee does. A block tee is a body, so
 * it stays while any pipe meets it. */
export const heals = (config: Config): boolean =>
  isJunction(config) && definitionOf(config.spec)?.junction?.body !== "block";

/**
 * teeLookOf returns what the lines draw at a tee: the body of an olet or block tee, or
 * its ends look, else the schematic's.
 */
export const teeLookOf = (
  config: schematic.SymbolNodeConfig,
  ends: schematic.Ends | undefined,
): schematic.Ends | Custom.TeeBody | undefined =>
  definitionOf(config.spec)?.junction?.body ?? config.ends ?? ends;

/** @returns whether the given port takes the pipe ends style. Without a port, returns
 * whether any pipe connection on the node takes that style. */
export const takesEnds = (config: Config, port?: string): boolean =>
  config.variant === "tank" ||
  (config.variant === SYMBOL_VARIANT && !ownsEnds(config.spec, port));

/** Reads the spec of a custom symbol. Returns undefined when it is not known. */
export type SpecOf = (
  key: schematic.symbol.Key,
) => Pick<schematic.symbol.Spec, "states"> | undefined;

const readoutStateOf = (
  { spec, states }: schematic.SymbolNodeConfig,
  specOf: SpecOf,
): schematic.symbol.State | undefined => {
  switch (spec.type) {
    case "builtin":
      return readoutState(BUILTINS.get(spec.name), true, states);
    case "custom":
      return readoutState(specOf(spec.key), false, states);
    case "missing":
      return undefined;
  }
};

/**
 * @returns whether the symbol that the config draws can show a readout. A custom symbol
 * cannot while its spec is not known.
 */
export const takesReadout = (
  config: Config,
  specOf: SpecOf,
): config is schematic.SymbolNodeConfig =>
  config.variant === SYMBOL_VARIANT && readoutStateOf(config, specOf) != null;

/**
 * @returns whether the readout of the config shows: as the config stores, else by the
 * default of its symbol. False for a config that takes no readout.
 */
export const showsReadout = (
  config: schematic.SymbolNodeConfig,
  specOf: SpecOf,
): boolean => {
  const state = readoutStateOf(config, specOf);
  return state != null && readoutShown(state, config.readout);
};

const bindsReadout = (config: schematic.SymbolNodeConfig, specOf: SpecOf): boolean => {
  const key = readoutStateOf(config, specOf)?.key;
  const source = config.states.find((b) => b.key === key)?.source;
  return source?.type === "channel" && source.key != null;
};

// These draw their text as their face, so no label sits around them.
const FACES: ReadonlySet<Variant> = new Set([
  "button",
  "off_page_reference",
  "text_box",
]);

// These draw their control state before their label. Stored places rely on the order.
const CONTROL_FIRST: ReadonlySet<Variant> = new Set(["input", "select", "setpoint"]);

/** What the items of a node depend on besides its config. */
export interface ItemsContext {
  specOf: SpecOf;
  /** name is the name of the node. */
  name: string;
  /** deleted holds the keys of the channels that the Core deleted. */
  deleted: ReadonlySet<channel.Key>;
}

// drawsControl returns whether the node shows its control icon, whoever has control.
const drawsControl = (config: LabeledNodeConfig, deleted: boolean): boolean => {
  if ("control" in config && config.control?.hidden === true) return false;
  if ("disabled" in config && config.disabled) return false;
  return Control.isDrawn(commandChannelsOf(config), deleted);
};

/**
 * @returns the items that the node draws around its symbol, in their start order. An
 * item that hides, or that has nothing to show, is left out.
 */
export const itemsOf = (
  config: LabeledNodeConfig,
  { specOf, name, deleted }: ItemsContext,
): Places.Placeable[] => {
  const items: Places.Placeable[] = [];
  if (!FACES.has(config.variant) && Label.drawnText(config.label, name) !== "")
    items.push({ itemKey: "label", location: labelStart(config) });
  if (
    config.variant === SYMBOL_VARIANT &&
    showsReadout(config, specOf) &&
    bindsReadout(config, specOf)
  )
    items.push({
      itemKey: "readout",
      location: Handle.smart("bottom", config.orientation),
    });
  if (config.variant === "tank" && Tank.showsReadout(config))
    items.push({ itemKey: "readout", location: Tank.readoutStart(config) });
  const commands = commandChannelsOf(config);
  // A button still works without its state.
  const states = config.variant === "button" ? [] : channelsOf(config);
  const isDeleted = [...states, ...commands].some((k) => deleted.has(k));
  if (drawsControl(config, isDeleted)) {
    const control = { itemKey: "control", location: "bottom", floating: true } as const;
    if (CONTROL_FIRST.has(config.variant)) items.unshift(control);
    else items.push(control);
  }
  return items;
};

const NO_SPEC: SpecOf = () => undefined;

/**
 * @returns the side of the node that its control icon floats on, by its settings and
 * not by who has control. Undefined when it shows no icon, when a person placed it, and
 * when it sits beside a readout.
 */
export const iconRoomOf = (config: Config): Keepout.IconRoom | undefined => {
  if (!isLabeled(config) || iconSideOf(config) != null) return undefined;
  if (!drawsControl(config, false)) return undefined;
  if (
    config.variant === SYMBOL_VARIANT &&
    showsReadout(config, NO_SPEC) &&
    bindsReadout(config, NO_SPEC)
  )
    return undefined;
  return !config.label.hidden && labelSide(config) === "bottom" ? "top" : "bottom";
};

/**
 * @returns the config with its readout shown or hidden. A choice that is the default of
 * the symbol stores none. A config that takes no readout returns unchanged.
 */
export const withReadoutShown = (
  config: schematic.SymbolNodeConfig,
  specOf: SpecOf,
  shown: boolean,
): schematic.SymbolNodeConfig => {
  const state = readoutStateOf(config, specOf);
  if (state == null) return config;
  return { ...config, readout: showReadout(state, config.readout, shown) };
};

/** @returns whether a pipe runs on through the symbol that the config draws, such as a
 * meter or a check valve. */
export const isInline = (config: Config): boolean =>
  config.variant === SYMBOL_VARIANT && definitionOf(config.spec)?.inline === true;

/** @returns how lines treat the symbol that the config draws. */
export const routingOf = (config: Config): Routing => {
  if (config.variant === SYMBOL_VARIANT) {
    const definition = definitionOf(config.spec);
    if (definition?.junction != null) return "center";
    if (definition?.linePart === true) return "under";
  }
  return resolveSpec(config.variant).routing ?? "around";
};
