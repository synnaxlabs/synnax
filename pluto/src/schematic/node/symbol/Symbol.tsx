// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { dimensions, direction } from "@synnaxlabs/x";
import { type ReactElement, type RefCallback, useState } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { useFittedCoils } from "@/schematic/assembly/coilHosts";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { labelInside, scalable } from "@/schematic/node/builtins";
import { Control } from "@/schematic/node/common/control";
import { Custom } from "@/schematic/node/common/custom";
import { Deleted } from "@/schematic/node/common/deleted";
import { Form as NodeForm } from "@/schematic/node/common/form";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Primitive } from "@/schematic/node/common/primitive";
import { Toggle } from "@/schematic/node/common/toggle";
import type { NodeProps, PreviewProps } from "@/schematic/node/spec";
import { bind } from "@/schematic/node/symbol/bind";
import { Prompt, type Request, type Sendable } from "@/schematic/node/symbol/Prompt";
import { Readout } from "@/schematic/node/symbol/Readout";
import { readoutShown, readoutState } from "@/schematic/node/symbol/readoutState";
import {
  resolveBuiltin,
  type Resolved,
  useResolved,
} from "@/schematic/node/symbol/resolve";
import { Warning } from "@/schematic/node/symbol/Warning";
import { Vessels } from "@/schematic/node/vessels";
import { Tooltip } from "@/schematic/tooltip";
import { Command } from "@/vis/command";
import { SymbolNode } from "@/vis/symbolNode";

type Config = schematic.SymbolNodeConfig;

const DEFAULT_CONTROL = Control.stateConfigZ.parse({});

// bindStates applies the bindings of states to the symbol of resolved.
const bindStates = (
  { spec, ...rest }: Resolved,
  states: Config["states"],
): Resolved => ({
  ...rest,
  spec: spec == null ? undefined : bind.spec(spec, states),
});

const placeAt = (
  { spec, frame }: Resolved,
  size: number,
  { orientation, mirrored }: Config,
): Custom.Placement | null => {
  if (spec == null) return null;
  const body = Custom.bodyInFrame({
    spec,
    frame,
    scale: size,
    orientation,
    mirrored,
  });
  if (body != null || frame == null) return body;
  // A drawing can fill its frame at just one scale. Keep its controls mounted
  // while it passes through that size.
  const dims = frame.dimensions;
  return {
    frame: dimensions.scale(
      direction.construct(orientation) === "y" ? dimensions.swap(dims) : dims,
      size * Primitive.resolveScale(spec.scale),
    ),
    inset: { left: 0, top: 0, right: 0, bottom: 0 },
  };
};

// layoutOf names what places the items beside a drawing while its node keeps its size.
const layoutOf = (placement: Custom.Placement | null): string => {
  if (placement == null) return "";
  const { top, right, bottom, left } = placement.inset;
  return `${top} ${right} ${bottom} ${left}`;
};

interface DrawnProps
  extends
    Resolved,
    Pick<Config, "color" | "orientation" | "mirrored" | "scale" | "motionDisabled"> {
  value: Custom.StateValues;
  /** defaulted holds the keys of the states whose node sets their default. */
  defaulted: ReadonlySet<string>;
  readings?: Record<string, Custom.Reading>;
  onClick?: () => void;
  partClicks?: Record<string, () => void>;
  onClickDelay?: Config["onClickDelay"];
  anchorRef?: RefCallback<HTMLElement>;
  disabled?: boolean;
  /** still draws the symbol as drawn, with no motion, as a thumbnail does. */
  still?: boolean;
}

const Drawn = ({
  spec,
  frame,
  builtin,
  openPorts,
  missing,
  failed,
  invalid,
  color,
  orientation,
  mirrored,
  scale,
  motionDisabled,
  value,
  defaulted,
  readings,
  onClick,
  partClicks,
  onClickDelay,
  anchorRef,
  disabled,
  still,
}: DrawnProps): ReactElement => {
  const [nodeColor] = Color.useValues([color]);
  const paints = Custom.usePaints(spec, value, { nodeColor, builtin, defaulted });
  if (missing || failed || invalid)
    return <Warning cause={missing ? "missing" : failed ? "failed" : "invalid"} />;
  const className = CSS.cls(
    CSS.B("symbol"),
    !builtin && CSS.BM("symbol", "custom"),
    openPorts && CSS.BM("symbol", "open-ports"),
  );
  const drawing = spec != null && (
    <Custom.Drawing
      spec={spec}
      builtin={builtin}
      orientation={orientation}
      mirrored={mirrored}
      scale={scale}
      paints={paints}
      readings={readings}
      motionDisabled={motionDisabled}
      still={still}
      partClicks={partClicks}
      onClickDelay={onClickDelay}
      frame={frame}
    />
  );
  if (onClick == null)
    return (
      <Primitive.Div ref={anchorRef} orientation={orientation} className={className}>
        {drawing}
      </Primitive.Div>
    );
  return (
    <Toggle.Button
      ref={anchorRef}
      orientation={orientation}
      className={className}
      onClick={onClick}
      onClickDelay={onClickDelay}
      disabled={disabled}
    >
      {drawing}
    </Toggle.Button>
  );
};

interface ReadoutOf extends schematic.FormatConfig {
  channel: channel.Key;
  /** state is the state that the readout shows, with the node's bindings. */
  state: schematic.symbol.State;
}

// readoutOf returns what the readout of a symbol shows. It is undefined when the
// readout hides, and for a state that reads no channel, which has no feedback to show.
// It binds the states itself, because the node's bound symbol is a new object for each
// reading, and the readout must not render for one.
const readoutOf = (
  resolved: Resolved,
  { readout, states }: Pick<Config, "readout" | "states">,
): ReadoutOf | undefined => {
  const own = readoutState(resolved.spec, resolved.builtin, states);
  if (own == null || !readoutShown(own, readout)) return undefined;
  const state = bindStates(resolved, states).spec?.states.find(
    (s) => s.key === own.key,
  );
  const binding = states.find((b) => b.key === own.key);
  if (state == null || binding?.source?.type !== "channel") return undefined;
  const { source, units, precision, notation } = binding;
  if (source.key == null) return undefined;
  const percent =
    state.type === "number" && state.bounds.lower === 0 && state.bounds.upper === 100;
  return {
    state,
    channel: source.key,
    units: units ?? (percent ? "%" : undefined),
    precision,
    notation,
  };
};

// MOVES is the least part of its range that a position leaves its lower bound by before
// the symbol is active, so a noisy sensor never makes it so.
const MOVES = 0.02;

/**
 * @returns whether a state that has a value is off its rest, such as an open valve or a
 * pump that is on. A rate never says that a pump is on, and a number on a symbol that
 * takes no command is a measurement.
 */
const isActive = (
  { states, commands }: schematic.symbol.Spec,
  drawing: schematic.symbol.Spec,
  { value, missing }: Pick<Reads, "value" | "missing">,
): boolean =>
  states.some((state) => {
    if (!value.has(state.key) || missing.has(state.key)) return false;
    const v = Custom.matched(state, value);
    if (state.type === "enumeration") {
      const own = drawing.states.find(({ key }) => key === state.key);
      return own?.type === "enumeration" && v !== Custom.restOf(state, own);
    }
    if (state.key === Flow.RATE.key || commands.length === 0) return false;
    const { lower, upper } = state.bounds;
    return Math.abs(v - lower) > MOVES * Math.abs(upper - lower);
  });

// isReading says whether the symbol measures a number, also while its readout hides.
const isReading = (
  spec: schematic.symbol.Spec,
  bindings: Pick<schematic.StateBinding, "key" | "source">[],
): boolean =>
  spec.states.some(({ type, key }) => {
    if (type !== "number") return false;
    const source = bindings.find((b) => b.key === key)?.source;
    return source?.type === "channel" && source.key != null;
  });

interface Reads {
  /** value holds the value of each state that has one, by its key. */
  value: ReadonlyMap<string, number>;
  /** missing holds the key of each state whose channel has no data. */
  missing: ReadonlySet<string>;
  /** commanded returns the newest command to a target, or null when none is known. */
  commanded: (target: bind.Target) => number | null;
}

interface ClickActions {
  send: (s: Sendable) => void;
  ask: (r: Request) => void;
}

// resolveClick returns what a click does for interaction, where spec is symbol with the
// node's bindings. It is undefined when a click does nothing, such as a command with no
// target.
const resolveClick = (
  interaction: schematic.symbol.Interaction | undefined,
  symbol: schematic.symbol.Spec | undefined,
  spec: schematic.symbol.Spec | undefined,
  { disabled, states, commands }: Pick<Config, "disabled" | "states" | "commands">,
  { value, missing, commanded }: Reads,
  { send, ask }: ClickActions,
): (() => void) | undefined => {
  if (symbol == null || spec == null || interaction == null || disabled)
    return undefined;
  if (interaction.type === "fire") {
    const command = spec.commands.find(({ key }) => key === interaction.command);
    const target = command == null ? undefined : bind.target(command, states, commands);
    if (command == null || target == null) return undefined;
    if (command.value.type === "fixed") {
      const s = { command, value: command.value.value, target };
      return () => send(s);
    }
    const state = spec.states.find(({ key }) => key === command.state);
    if (state == null) return undefined;
    return () => ask({ type: "ask", command, target, state });
  }
  const [a, b] = interaction.commands.map((key): Sendable | undefined => {
    const command = spec.commands.find((c) => c.key === key);
    if (command?.value.type !== "fixed") return undefined;
    const target = bind.target(command, states, commands);
    return target == null ? undefined : { command, value: command.value.value, target };
  });
  const state = spec.states.find(({ key }) => key === a?.command.state);
  const own = symbol.states.find(({ key }) => key === a?.command.state);
  if (a == null || b == null || state == null || own == null) return undefined;
  return () => {
    // Command values, also the newest one, pass through the symbol's match, and the
    // state value through the node's.
    const current = Custom.matched(state, value);
    const sent = commanded(a.target);
    const known =
      !missing.has(state.key) &&
      (sent == null || Custom.matched(own, sent) === current);
    if (known && current === Custom.matched(own, a.value)) send(b);
    else if (known && current === Custom.matched(own, b.value)) send(a);
    else ask({ type: "choose", options: [a, b] });
  };
};

export const Node = ({
  nodeKey,
  name,
  onNameChange,
  config,
  selected,
  onConfigChange,
}: NodeProps<Config>): ReactElement => {
  const {
    label,
    places,
    orientation,
    mirrored,
    scale,
    color,
    states,
    stalenessTimeout,
    motionDisabled,
  } = config;
  const tubesOf = Handle.useTubes();
  const tubes = tubesOf(nodeKey);
  const resolved = useResolved(config.spec, tubes, scale, config);
  const size = Primitive.resolveScale(scale);
  const placed = placeAt(resolved, size, config);
  const layout = layoutOf(placed);
  const place = (ratio: number): Custom.Placement | null => {
    if (ratio === 1) return placed;
    const next = size * ratio;
    const drawing =
      config.spec.type === "builtin"
        ? resolveBuiltin(config.spec.name, tubes, next, config)
        : resolved;
    return placeAt(drawing, next, config);
  };
  const bound = bindStates(resolved, states);
  const readout = readoutOf(resolved, config);
  const commandChannels =
    bound.spec == null ? [] : bind.commandChannels(bound.spec, states, config.commands);
  const controlled = config.disabled ? [] : commandChannels;
  const { lost: taken, guard } = Control.usePart(nodeKey, name, controlled);
  const { readings, set } = SymbolNode.use({
    aetherKey: nodeKey,
    sources: bind.sources(bind.channels(states)),
    sinks: bind.sinks(commandChannels),
    stalenessTimeout,
  });
  const deleted = Channel.useAnyDeleted([...bind.channels(states), ...commandChannels]);
  const value = bind.values(states, readings);
  const missing = bind.missing(states, readings);
  const lastSent = Command.useLastSent({
    reported: bind.reported(commandChannels, readings),
    lost: taken,
  });
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [request, setRequest] = useState<Request>();
  const [promptVisible, setPromptVisible] = useState(false);
  Tooltip.useHidden(promptVisible);
  const send = ({ target, value: v }: Sendable): void => {
    if (target.type === "channel") {
      const key = target.channel.toString();
      set(key, v);
      lastSent.record(key, v);
    } else
      onConfigChange({
        states: states.map((s) =>
          s.key === target.state ? { ...s, source: { type: "local", value: v } } : s,
        ),
      });
  };
  const reads: Reads = {
    value,
    missing,
    commanded: (target) =>
      target.type === "channel" ? lastSent.get(target.channel.toString()) : null,
  };
  const actions = {
    send,
    ask: (r: Request) => {
      setRequest(r);
      setPromptVisible(true);
    },
  };
  // The guard comes before a prompt, so a person never fills one that cannot send.
  const clickOf = (interaction?: schematic.symbol.Interaction) => {
    const click = resolveClick(
      interaction,
      resolved.spec,
      bound.spec,
      config,
      reads,
      actions,
    );
    return click == null ? undefined : guard(click);
  };
  const interactions = bound.spec?.interactions ?? [];
  const onClick = clickOf(interactions.find(({ part }) => part == null));
  const partClicks: Record<string, () => void> = {};
  for (const interaction of interactions) {
    if (interaction.part == null) continue;
    const click = clickOf(interaction);
    if (click != null) partClicks[interaction.part] = click;
  }
  const { unmatched, abnormal } = Custom.useMatch(bound.spec, value);
  const staleIndicated = bind.stale(states, readings);
  const unknown = missing.size > 0 || unmatched;
  Lens.useReport(nodeKey, {
    active:
      bound.spec != null &&
      resolved.spec != null &&
      isActive(bound.spec, resolved.spec, { value, missing }),
    control: commandChannels.length > 0 && !config.disabled,
    reading: bound.spec != null && isReading(bound.spec, states),
    offNominal: abnormal,
    lost: taken || deleted || staleIndicated || unknown,
  });
  const { name: entryName, names } = Custom.useEntryNames(readout?.state, value);
  const fitted = useFittedCoils().has(nodeKey);
  const scaleResize = Grid.useScaleResize(config, onConfigChange);
  const minimum = NodeForm.minimumScale(config);
  const inside = config.spec.type === "builtin" && labelInside(config.spec.name);
  return (
    <Grid.Grid
      editable={selected}
      nodeKey={nodeKey}
      orientation={orientation}
      mirrored={mirrored}
      onRotate={onConfigChange}
      places={places}
      onPlacesChange={onConfigChange}
      place={place}
      minHeight={
        minimum == null || placed == null
          ? undefined
          : (placed.frame.height * minimum) / size
      }
      allowCenter={inside}
      {...(scalable(config, fitted) ? scaleResize : {})}
    >
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
        location={inside ? "center" : "top"}
      />
      {readout != null && (
        <Readout
          nodeKey={nodeKey}
          orientation={orientation}
          channel={readout.channel}
          name={readout.state.type === "enumeration" ? entryName : null}
          names={readout.state.type === "enumeration" ? names : undefined}
          units={readout.units}
          range={readout.state.type === "number" ? readout.state.bounds : undefined}
          precision={readout.precision}
          notation={readout.notation}
          layout={layout}
        />
      )}
      <Control.State
        nodeKey={nodeKey}
        config={config.control ?? DEFAULT_CONTROL}
        channels={controlled}
        deleted={deleted}
      />
      <Indicator.Corner stale={staleIndicated} unknown={unknown} />
      {deleted && <Deleted.Item />}
      <Drawn
        {...bound}
        color={color}
        orientation={orientation}
        mirrored={mirrored}
        scale={scale}
        motionDisabled={motionDisabled}
        value={value}
        defaulted={bind.defaulted(states)}
        readings={bind.stateReadings(states, readings)}
        onClick={onClick}
        partClicks={deleted ? undefined : partClicks}
        onClickDelay={config.onClickDelay}
        anchorRef={setAnchor}
        disabled={deleted}
      />
      <Dialog.Frame
        visible={promptVisible}
        onVisibleChange={setPromptVisible}
        anchor={anchor}
      >
        {/* The prompt mounts for each open, so a typed value never outlives it. */}
        {promptVisible && request != null && (
          <Prompt
            request={request}
            onSend={(s) => {
              setPromptVisible(false);
              guard(send)(s);
            }}
          />
        )}
      </Dialog.Frame>
    </Grid.Grid>
  );
};

const NO_VALUES: Custom.StateValues = new Map();

export const Preview = (config: PreviewProps<Config>): ReactElement =>
  config.spec.type === "builtin" && Vessels.JUNCTIONS.has(config.spec.name) ? (
    <Vessels.JunctionPreview {...config} name={config.spec.name} />
  ) : (
    <DrawingPreview {...config} />
  );

const DrawingPreview = (config: PreviewProps<Config>): ReactElement => {
  const { color, orientation, mirrored, scale, motionDisabled, states } = config;
  // A preview shows the drawing alone, so its host centers it. The frame keeps the box
  // of a node on the canvas, where stored positions need it.
  const { frame: _, ...bound } = bindStates(
    useResolved(config.spec, undefined, scale, config),
    states,
  );
  return (
    <Drawn
      {...bound}
      color={color}
      orientation={orientation}
      mirrored={mirrored}
      scale={scale}
      motionDisabled={motionDisabled}
      still
      value={NO_VALUES}
      defaulted={bind.defaulted(states)}
    />
  );
};
