// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, dimensions, direction } from "@synnaxlabs/x";
import { type ReactElement, type RefCallback, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { definitionOf, minimumScale, scalable } from "@/schematic/node/builtins";
import { Control } from "@/schematic/node/common/control";
import { Custom } from "@/schematic/node/common/custom";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Readout } from "@/schematic/node/common/readout";
import { Shell } from "@/schematic/node/common/shell";
import { Toggle } from "@/schematic/node/common/toggle";
import type { NodeProps, PreviewProps } from "@/schematic/node/spec";
import { Bind } from "@/schematic/node/symbol/bind";
import { Prompt, type Request, type Sendable } from "@/schematic/node/symbol/Prompt";
import { readoutShown, readoutState } from "@/schematic/node/symbol/readoutState";
import {
  resolveBuiltin,
  type Resolved,
  useResolved,
} from "@/schematic/node/symbol/resolve";
import { Warning } from "@/schematic/node/symbol/Warning";
import { Vessels } from "@/schematic/node/vessels";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Tooltip } from "@/schematic/tooltip";
import { Command } from "@/vis/command";
import type { command } from "@/vis/command/aether";
import { Diagram } from "@/vis/diagram";
import { Options } from "@/vis/options";
import { Problem } from "@/vis/problem";

type Config = schematic.SymbolNodeConfig;

const DEFAULT_CONTROL = Control.stateConfigZ.parse({});

// useBound applies the bindings of states to the symbol of resolved. It is a hook so
// that the compiler caches the result. A new spec on each live value would draw and
// measure the symbol again.
const useBound = ({ spec, ...rest }: Resolved, states: Config["states"]): Resolved => ({
  ...rest,
  spec: spec == null ? undefined : Bind.spec(spec, states),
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
  /** defaulted holds the keys of the states whose node sets their default. */
  defaulted: ReadonlySet<string>;
  readings: Custom.Readings;
  onClick?: () => void;
  partClicks?: Record<string, () => void>;
  onClickDelay?: Config["onClickDelay"];
  anchorRef?: RefCallback<HTMLElement>;
  disabled?: boolean;
  /**
   * outline is the line that a light follows while the device can still respond to what
   * a person sent. Absent, there is no light.
   */
  outline?: Custom.Outline | null;
  /** still draws the symbol as drawn, with no motion, as a thumbnail does. */
  still?: boolean;
}

const Drawn = ({
  spec,
  frame,
  cycle,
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
  defaulted,
  readings,
  onClick,
  partClicks,
  onClickDelay,
  anchorRef,
  disabled,
  outline,
  still,
}: DrawnProps): ReactElement => {
  const [nodeColor] = Color.useValues([color]);
  const t = Theming.use();
  const looks = Custom.usePaints(spec, readings, { nodeColor, builtin, defaulted });
  // Under the light the outline is gray, whatever state it shows.
  const paints =
    outline == null || outline.selectors.length === 0
      ? looks
      : [...looks, { selectors: outline.selectors, stroke: Custom.grayOf("wall", t) }];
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
      cycle={cycle}
      light={outline == null ? undefined : { outline, color: nodeColor }}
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
const readoutOf = (
  resolved: Resolved,
  bound: Resolved,
  { readout, states }: Pick<Config, "readout" | "states">,
): ReadoutOf | undefined => {
  const own = readoutState(resolved.spec, resolved.builtin, states);
  if (own == null || !readoutShown(own, readout)) return undefined;
  const state = bound.spec?.states.find((s) => s.key === own.key);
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

type Names = Pick<Readout.ItemProps, "name" | "names">;

const NO_NAMES: Names = { name: null };

// useNames returns the name that a readout shows for what its state found, and the
// names that size it. The name is blank with no data and while the enumeration loads.
// It is a hook so that the compiler caches the result, as useBound does.
const useNames = (
  readout: ReadoutOf | undefined,
  entries: ReadonlyMap<string, Custom.Found>,
): Names => {
  if (readout?.state.type !== "enumeration") return NO_NAMES;
  const { entry, enumeration } = entries.get(readout.state.key) ?? {};
  return {
    name: entry == null ? (entry === null ? null : "") : Options.optionName(entry),
    names: enumeration?.entries.map(Options.optionName) ?? [],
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
  readings: Custom.Readings,
): boolean =>
  states.some((state) => {
    const value = readings.get(state.key)?.value;
    if (value == null || Number.isNaN(value)) return false;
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

interface Reads extends Pick<Bind.UseReturn, "readings"> {
  /** newest returns the newest command to a target, or null when none is known. */
  newest: (target: Bind.Target) => number | null;
}

interface ClickActions {
  send: (s: Sendable) => void;
  ask: (r: Request) => void;
}

interface UseWaitProps {
  /** What the symbol sent last. */
  sent: command.Sent<number>;
  /** own is the state of that command in the drawing, and bound with its bindings. */
  own?: schematic.symbol.State;
  bound?: schematic.symbol.State;
  /** reports is true when the state reads a channel. */
  reports: boolean;
  readings: Custom.Readings;
}

// useWait follows the command that a person sent last. The state of a switch or a valve
// waits for the entry that the command selects, and any other for its number.
const useWait = ({
  sent,
  own,
  bound,
  reports,
  readings,
}: UseWaitProps): command.WaitPhase => {
  const value = bound == null ? undefined : readings.get(bound.key)?.value;
  const known = bound != null && value != null && !Number.isNaN(value);
  const isEntry = own?.type === "enumeration";
  const shown = isEntry && sent.value != null ? Custom.matched(own, sent.value) : null;
  return Command.useWait<number | string>({
    sent: isEntry ? { ...sent, value: shown?.toString() ?? null } : sent,
    reports,
    reported: !known ? null : isEntry ? Custom.matched(bound, value).toString() : value,
  });
};

// resolveClick returns what a click does for interaction, where spec is symbol with the
// node's bindings. It is undefined when a click does nothing, such as a command with no
// target.
const resolveClick = (
  interaction: schematic.symbol.Interaction | undefined,
  symbol: schematic.symbol.Spec | undefined,
  spec: schematic.symbol.Spec | undefined,
  { disabled, states, commands }: Pick<Config, "disabled" | "states" | "commands">,
  { readings, newest }: Reads,
  { send, ask }: ClickActions,
): (() => void) | undefined => {
  if (symbol == null || spec == null || interaction == null || disabled)
    return undefined;
  if (interaction.type === "fire") {
    const command = spec.commands.find(({ key }) => key === interaction.command);
    const target = command == null ? undefined : Bind.target(command, states, commands);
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
    const target = Bind.target(command, states, commands);
    return target == null ? undefined : { command, value: command.value.value, target };
  });
  const state = spec.states.find(({ key }) => key === a?.command.state);
  const own = symbol.states.find(({ key }) => key === a?.command.state);
  if (a == null || b == null || state == null || own == null) return undefined;
  return () => {
    // Command values, also the newest one, pass through the symbol's match, and the
    // state value through the node's.
    const value = readings.get(state.key)?.value;
    const current = Custom.matched(state, value);
    const sent = newest(a.target);
    const known =
      !Number.isNaN(value) && (sent == null || Custom.matched(own, sent) === current);
    if (known && current === Custom.matched(own, a.value)) send(b);
    else if (known && current === Custom.matched(own, b.value)) send(a);
    else ask({ type: "choose", options: [a, b] });
  };
};

/**
 * @returns the box as wide as body and as high as the symbol with the items outside its
 * body, such as its name and its readout, in the coordinates that place body. A dialog
 * above or below it covers no item, and still lines up with the drawing.
 */
const promptBox = (nodeKey: string, body: HTMLElement): box.Box => {
  const parent = body.offsetParent;
  const symbol = Diagram.selectNodesScreenBounds(Diagram.selectNode(nodeKey));
  if (!(parent instanceof HTMLElement) || symbol == null) return box.ZERO;
  const origin = parent.getBoundingClientRect();
  const drawn = body.getBoundingClientRect();
  const zoom = origin.width / parent.offsetWidth;
  return box.construct(
    {
      x: (drawn.left - origin.left) / zoom - parent.clientLeft,
      y: (box.top(symbol) - origin.top) / zoom - parent.clientTop,
    },
    { width: drawn.width / zoom, height: box.height(symbol) / zoom },
  );
};

export const Node = (props: NodeProps<Config>): ReactElement => {
  const { nodeKey, name, onConfigChange, config } = props;
  const {
    orientation,
    mirrored,
    scale,
    color,
    states,
    stalenessTimeout,
    motionDisabled,
  } = config;
  const tubes = Handle.useTubes(nodeKey);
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
  const bound = useBound(resolved, states);
  const readout = readoutOf(resolved, bound, config);
  const targets =
    bound.spec == null ? [] : Bind.commandTargets(bound.spec, states, config.commands);
  const commandChannels =
    bound.spec == null ? [] : Bind.commandChannels(bound.spec, states, config.commands);
  const controlled = config.disabled ? [] : commandChannels;
  const { lost: taken, guard } = Control.usePart(nodeKey, name, controlled);
  const { readings, commanded, deleted, set } = Bind.use({
    aetherKey: nodeKey,
    states,
    commands: targets,
    stalenessTimeout,
  });
  const commands = Command.useNewest({
    reported: commanded,
    lost: taken,
    channels: Bind.channels(states),
  });
  // The key of the state of the command that a person sent last.
  const [askedState, setAskedState] = useState<string>();
  const isAsked = ({ key }: Pick<schematic.symbol.State, "key">): boolean =>
    key === askedState;
  const source = states.find(isAsked)?.source;
  const wait = useWait({
    sent: commands.sent,
    own: resolved.spec?.states.find(isAsked),
    bound: bound.spec?.states.find(isAsked),
    reports: source?.type === "channel" && source.key != null,
    readings,
  });
  const [body, setBody] = useState<HTMLElement | null>(null);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [bounds, setBounds] = useState(box.ZERO);
  const [request, setRequest] = useState<Request>();
  const [promptVisible, setPromptVisible] = useState(false);
  Tooltip.useHidden(promptVisible);
  const send = ({ command, target, value: v }: Sendable): void => {
    if (target.type === "channel") {
      const key = Bind.targetKey(target);
      set(key, v);
      commands.record(key, v);
      setAskedState(command.state);
    } else
      onConfigChange({
        states: states.map((s) =>
          s.key === target.state ? { ...s, source: { type: "local", value: v } } : s,
        ),
      });
  };
  const newest = (target: Bind.Target): number | null =>
    target.type === "channel" ? commands.get(Bind.targetKey(target)) : null;
  const actions = {
    send,
    ask: (r: Request) => {
      if (body != null) setBounds(promptBox(nodeKey, body));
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
      { readings, newest },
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
  const entries = Custom.useEntries(bound.spec, readings);
  const found = Array.from(entries.values()).filter((f) => f.enumeration != null);
  const stale = Bind.channelsWhere(states, (key) => readings.get(key)?.stale === true);
  const missing = Bind.channelsWhere(states, (key) =>
    Number.isNaN(readings.get(key)?.value),
  );
  const unmatched = Bind.channelsWhere(states, (key) => {
    const { enumeration, entry } = entries.get(key) ?? {};
    return enumeration != null && entry === null;
  });
  const isDeleted = deleted.length > 0;
  Lens.useReport(nodeKey, {
    active:
      bound.spec != null &&
      resolved.spec != null &&
      isActive(bound.spec, resolved.spec, readings),
    control: commandChannels.length > 0 && !config.disabled,
    reading: bound.spec != null && isReading(bound.spec, states),
    offNominal: found.some(({ entry }) => entry?.abnormal === true),
    lost: taken || Problem.isShown({ stale, missing, unmatched, deleted }),
  });
  const names = useNames(readout, entries);
  const fitted = Accessories.useFitted().has(nodeKey);
  const scaleResize = Grid.useScaleResize(config, onConfigChange);
  const minimum = minimumScale(config);
  const inside = definitionOf(config.spec)?.labelInside === true;
  return (
    <Shell.Shell
      {...props}
      grid={{
        orientation,
        mirrored,
        onRotate: onConfigChange,
        place,
        minHeight:
          minimum == null || placed == null
            ? undefined
            : (placed.frame.height * minimum) / size,
        inside: inside ? ["label"] : undefined,
        ...(scalable(config, fitted) ? scaleResize : {}),
      }}
      labelLocation={inside ? "center" : "top"}
      stale={stale}
      missing={missing}
      unmatched={unmatched}
      deleted={deleted}
      unapplied={wait === "unapplied"}
    >
      {readout != null && (
        <Readout.Item
          nodeKey={nodeKey}
          // Each drawing has its actuator at its top, so the readout starts away
          // from it.
          start={Handle.smart("bottom", orientation)}
          channel={readout.channel}
          name={names.name}
          names={names.names}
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
        deleted={isDeleted}
      />
      <Drawn
        {...bound}
        color={color}
        orientation={orientation}
        mirrored={mirrored}
        scale={scale}
        motionDisabled={motionDisabled}
        defaulted={Bind.defaulted(states)}
        readings={readings}
        onClick={onClick}
        partClicks={isDeleted ? undefined : partClicks}
        onClickDelay={config.onClickDelay}
        anchorRef={setBody}
        disabled={isDeleted}
        outline={
          wait === "waiting" && resolved.spec != null
            ? Custom.outlineOf(resolved.spec)
            : undefined
        }
      />
      {/* The items draw outside the box of the node, so no element of it can place the
      prompt clear of them. */}
      {promptVisible && (
        <div
          ref={setAnchor}
          style={{ ...box.css(bounds), position: "absolute", pointerEvents: "none" }}
        />
      )}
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
    </Shell.Shell>
  );
};

export const Preview = (config: PreviewProps<Config>): ReactElement =>
  config.spec.type === "builtin" && definitionOf(config.spec)?.junction != null ? (
    <Vessels.JunctionPreview {...config} name={config.spec.name} />
  ) : (
    <DrawingPreview {...config} />
  );

const DrawingPreview = (config: PreviewProps<Config>): ReactElement => {
  const { color, orientation, mirrored, scale, motionDisabled, states } = config;
  // A preview shows the drawing alone, so its host centers it. The frame keeps the box
  // of a node on the canvas, where stored positions need it.
  const { frame: _, ...bound } = useBound(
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
      readings={Custom.NO_READINGS}
      defaulted={Bind.defaulted(states)}
    />
  );
};
