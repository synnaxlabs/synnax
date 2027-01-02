// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Controls.css";

import type { channel, table } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, location, primitive, text, TimeSpan, xy } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useState,
} from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Bar, StateFill } from "@/table/cells/Bar";
import { Content } from "@/table/cells/Cell";
import type { VariantProps } from "@/table/cells/Cells";
import { useEditable } from "@/table/cells/editable";
import { Problems } from "@/table/cells/Problems";
import { useShownText } from "@/table/cells/shownText";
import { DeletedBadge, UnappliedBadge } from "@/table/cells/StaleBadge";
import { telem } from "@/telem/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { Button as BaseButton } from "@/vis/button";
import { Command } from "@/vis/command";
import { command } from "@/vis/command/aether";
import { Options } from "@/vis/options";
import { Problem } from "@/vis/problem";
import { Readout } from "@/vis/readout";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { StateIndicator } from "@/vis/stateIndicator";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const NONE: channel.Key[] = [];

// stateKey returns the key of the element that follows the state channel of a control.
const stateKey = (cellKey: string): string => `${cellKey}-state`;

/** The name of each control cell. */
export const CONTROL_NAMES = {
  button: "Button",
  switch: "Switch",
  setpoint: "Setpoint",
  select: "Select",
} as const satisfies Partial<Record<table.CellConfigType, string>>;

type Variant = keyof typeof CONTROL_NAMES;

// The text of a select.
const SELECT_LEVEL = "h5";
// The state beside a field is smaller than the field and quieter.
const STATE_WEIGHT = 450;

/** The least width in px of a cell that shows every part of its control. */
export const MIN_WIDTHS = {
  button: 100,
  switch: 100,
  select: 220,
} as const satisfies Partial<Record<Variant, number>>;

interface SetpointWidths {
  /** The least width that shows a number such as 1000.5 beside Set. */
  number: number;
  /** The least width that shows the units, beside such a number. */
  units: number;
  /**
   * The least width that shows the state too. It holds such a number whole, also while
   * a person types it beside Set.
   */
  state: number;
  /** The width of a step button without its digits. */
  stepSides: number;
  /** The width of one digit of a step button. */
  stepDigit: number;
}

/**
 * The widths in px of the parts of a setpoint, by the size of its text. The least
 * widths are those of a setpoint with no steps.
 */
export const SETPOINT_WIDTHS: Record<text.Level, SetpointWidths> = {
  tiny: { number: 160, units: 140, state: 230, stepSides: 28, stepDigit: 8 },
  small: { number: 165, units: 140, state: 230, stepSides: 28, stepDigit: 8 },
  p: { number: 170, units: 170, state: 240, stepSides: 28, stepDigit: 8 },
  h5: { number: 175, units: 170, state: 240, stepSides: 29, stepDigit: 8 },
  h4: { number: 190, units: 180, state: 270, stepSides: 30, stepDigit: 9 },
  h3: { number: 215, units: 210, state: 320, stepSides: 33.5, stepDigit: 11.5 },
  h2: { number: 245, units: 240, state: 370, stepSides: 38, stepDigit: 14.5 },
  h1: { number: 275, units: 270, state: 420, stepSides: 42.5, stepDigit: 17.5 },
};

// The width in px that the two step buttons take. The page sizes each to its number.
const stepsWidth = ({
  level,
  step,
}: Pick<table.SetpointCellConfig, "level" | "step">): number => {
  if (step == null) return 0;
  const { stepSides, stepDigit } = SETPOINT_WIDTHS[level];
  return 2 * (stepSides + stepDigit * step.toString().length);
};

/** @returns the least width in px that shows every part of a setpoint. */
export const setpointWidth = (
  config: Pick<table.SetpointCellConfig, "level" | "step">,
): number => SETPOINT_WIDTHS[config.level].state + stepsWidth(config);

const COLOR = CSS.variable("symbol-color");

const PADDING = 6;
const ICON_SIZE = 20;
const STATE_PART = 0.4;
// The space before the state, in theme base sizes, as in the style sheet of a name.
const STATE_SIDE = 1.5;

// The state takes a part of the width that the icon and the step buttons leave. The
// canvas draws a number there, so the page takes its size from here too.
const stateBox = (cell: box.Box, steps: number = 0): box.Box => {
  const free = box.width(cell) - ICON_SIZE - 4 * PADDING - steps;
  const width = PADDING + Math.max(0, Math.round(free * STATE_PART));
  return box.construct(xy.ZERO, { width, height: box.height(cell) });
};

interface StatefulProps extends Pick<VariantProps, "box"> {
  stateChannel: channel.Key;
}

// A cut number can read as another number, so a cell with no room for the state of its
// control leaves the state out.
const showsState = (
  { box: b, stateChannel }: StatefulProps,
  minWidth: number,
): boolean => primitive.isNonZero(stateChannel) && box.width(b) >= minWidth;

interface UseCommandProps {
  cellKey: string;
  commandChannel: channel.Key;
  stateChannel?: channel.Key;
}

interface UseCommandReturn {
  /** deleted holds the channels of the cell that the Core deleted. */
  deleted: channel.Key[];
  /** lost is true when another took the cell from this table. */
  lost: boolean;
  disabled: boolean;
  guard: Control.Parts.Guard;
}

// Registers the command of a cell with the control of the table.
const useCommand = (
  variant: Variant,
  { cellKey, commandChannel, stateChannel = 0 }: UseCommandProps,
): UseCommandReturn => {
  const deleted = [...Channel.useDeletedKeys([commandChannel, stateChannel])];
  const { lost, guard } = Control.Parts.usePart(cellKey, CONTROL_NAMES[variant], [
    commandChannel,
  ]);
  return {
    deleted,
    lost,
    disabled: deleted.length > 0 || primitive.isZero(commandChannel),
    guard,
  };
};

interface UseSettableReturn extends UseCommandReturn {
  /** The last value sent, by any session. */
  value: number | null;
  /** Sends value, and returns false when another has control and it cannot go out. */
  send: (value: number) => boolean;
}

interface UseSettableProps extends UseCommandProps {
  /** The unit of the value. */
  units?: string;
}

// Registers the command of a cell that follows the value it sends.
const useSettable = (variant: Variant, props: UseSettableProps): UseSettableReturn => {
  const { cellKey, commandChannel, units = "" } = props;
  const command = useCommand(variant, props);
  const { set, value } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel, units }),
    source: telem.streamChannelValue({
      channel: commandChannel,
      units,
      // A setpoint shows the number, and a conversion adds digits that no entry has.
      shortest: variant === "setpoint" || units !== "",
    }),
  });
  return { ...command, value, send: command.guard(set) };
};

interface FrameProps extends PropsWithChildren, Pick<VariantProps, "cellKey"> {
  variant: Variant;
  commandChannel: channel.Key;
  deleted: channel.Key[];
  /** What a copy of the cell gives. A state before the control gives its own. */
  text?: string;
  /** What the cell shows before its control. */
  state?: ReactNode;
  /** The problems of the state, when the state before the control shows none. */
  problems?: ReactNode;
  /** What fills the bar under the control. A control with no bar leaves it out. */
  bar?: ReactNode;
  /** What the cell shows of the value that a person sent from it. */
  wait: command.WaitPhase;
  controlRef?: (el: HTMLDivElement | null) => void;
}

// Frame holds a control, with who has control of it beside it. In edit mode a click
// selects the cell, so the control takes no press and no key.
const Frame = ({
  variant,
  cellKey,
  commandChannel,
  deleted,
  text,
  state,
  problems,
  bar,
  wait,
  controlRef,
  children,
}: FrameProps): ReactElement => {
  const editable = useEditable();
  const isDeleted = deleted.length > 0;
  useShownText(cellKey, isDeleted ? undefined : text);
  const faded = Problem.useIsFaded(cellKey);
  return (
    <Content
      kind="control"
      faded={faded}
      style={isDeleted ? { textAlign: "center" } : undefined}
    >
      {isDeleted ? (
        <>
          <Channel.Deleted />
          <Problems cellKey={cellKey} deleted={deleted} />
        </>
      ) : (
        <>
          {state}
          <div
            ref={controlRef}
            className={CSS.cls(
              CSS.BE("table", "control"),
              CSS.BEM("table", "control", variant),
              bar != null && CSS.BEM("table", "control", "barred"),
            )}
            inert={editable}
          >
            {children}
            {bar != null && <Bar className={CSS.BE("table", "control-bar")}>{bar}</Bar>}
          </div>
          {problems}
          {wait === "unapplied" && <UnappliedBadge />}
        </>
      )}
      {!deleted.includes(commandChannel) && (
        <Control.Parts.Icon
          part={cellKey}
          inert={editable}
          propagateClick={editable}
          room={!isDeleted}
        />
      )}
    </Content>
  );
};

/**
 * Button is a cell that sends a command on a press. A bar under it has the color of the
 * state that the device reports.
 */
export const Button = (props: VariantProps<table.ButtonCellConfig>): ReactElement => {
  const {
    cellKey,
    commandChannel,
    stateChannel,
    enumeration,
    stalenessTimeout,
    mode,
    onClickDelay,
    label,
  } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  const { deleted, lost, guard } = useCommand("button", props);
  // A button still works without its state, as it must for a stop button.
  const isDeleted = deleted.includes(commandChannel);
  const { stale, received, unmatched, ...state } = BaseButton.useReported({
    aetherKey: stateKey(cellKey),
    stateChannel,
    enumeration,
    stalenessTimeout,
  });
  const { wait, ...presses } = BaseButton.useWait({
    aetherKey: `${cellKey}-command`,
    commandChannel,
    stateChannel,
    deleted: deleted.includes(stateChannel),
    mode,
    lost,
    on: state.on,
    received,
  });
  const handlers = BaseButton.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel }),
    mode,
    guard,
    ...presses,
  });
  return (
    <Frame
      {...props}
      variant="button"
      deleted={isDeleted ? deleted : NONE}
      wait={wait}
      bar={
        primitive.isNonZero(stateChannel) ? (
          <StateFill value={state.color} />
        ) : undefined
      }
      problems={
        <>
          <Problems
            cellKey={cellKey}
            channel={stateChannel}
            stale={stale}
            received={received}
            unmatched={unmatched}
            deleted={deleted}
          />
          {deleted.includes(stateChannel) && <DeletedBadge />}
        </>
      }
    >
      <BaseButton.Button
        {...handlers}
        mode={mode}
        onClickDelay={onClickDelay}
        fillColor={fillColor}
        size="small"
        full="x"
        justify="center"
        disabled={isDeleted || primitive.isZero(commandChannel)}
      >
        <Text.Text level="small" color="inherit" overflow="fade">
          {label || CONTROL_NAMES.button}
        </Text.Text>
      </BaseButton.Button>
      {wait === "waiting" && <Command.BoxLight solid color={fillColor} />}
    </Frame>
  );
};

const OFF = { key: "off", name: "Off", value: 0 };
const ON = { key: "on", name: "On", value: 1 };
const SWITCH_STATES: Options.State[] = [OFF, ON];

/**
 * Switch is a cell that turns a device on and off. It shows what the device reports and
 * never what was sent. A click asks for the value when the device reports neither side,
 * or does not follow the last command.
 */
export const Switch = (props: VariantProps<table.SwitchCellConfig>): ReactElement => {
  const { cellKey, commandChannel, stateChannel, stalenessTimeout, onClickDelay } =
    props;
  const [fillColor] = Color.useValues([props.fillColor]);
  const { deleted, lost, disabled, guard, value, send } = useSettable("switch", props);
  const { key, unmatched, stale, received } = StateIndicator.use({
    aetherKey: stateKey(cellKey),
    source: telem.streamChannelValue({ channel: stateChannel }),
    options: SWITCH_STATES,
    stalenessTimeout,
  });
  const state = SWITCH_STATES.find((s) => s.key === key);
  const channel = commandChannel.toString();
  const commands = Command.useNewest({
    reported: { [channel]: value },
    lost,
    channels: [commandChannel, stateChannel],
  });
  const wait = Command.useWait({
    sent: commands.sent,
    reports: primitive.isNonZero(stateChannel),
    reported: state?.value ?? null,
  });
  const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
  const [asking, setAsking] = useState(false);
  const ask = guard(() => setAsking(true));
  const sendAndRecord = (v: number): void => {
    if (send(v)) commands.record(channel, v);
  };
  const handleChange = (): void => {
    const newest = commands.get(channel);
    const pending = state != null && newest != null && newest !== state.value;
    if (state == null || pending) ask();
    else sendAndRecord(state === ON ? OFF.value : ON.value);
  };
  const tint = color.rgbaString(fillColor);
  const style: CSSProperties = { [COLOR]: tint };
  return (
    <Frame
      {...props}
      variant="switch"
      deleted={deleted}
      wait={wait}
      text={state?.name}
      problems={
        <Problems
          cellKey={cellKey}
          channel={stateChannel}
          stale={stale}
          received={received}
          unmatched={unmatched}
        />
      }
      controlRef={setAnchor}
    >
      <Input.Switch
        aria-label={CONTROL_NAMES.switch}
        value={state === ON}
        indeterminate={state == null}
        onChange={handleChange}
        onClickDelay={new TimeSpan(onClickDelay)}
        disabled={disabled}
        style={style}
        className={CSS.cls(
          CSS.symbolColored,
          CSS.BE("table", "switch"),
          tint != null && CSS.M("colored"),
        )}
      />
      {wait === "waiting" && (
        <Command.BoxLight
          solid={state === ON}
          color={fillColor}
          className={CSS.BE("table", "switch-light")}
        />
      )}
      {asking && (
        <Dialog.Frame visible onVisibleChange={setAsking} anchor={anchor}>
          <Command.ChoiceMenu
            aria-label="Commands"
            choices={SWITCH_STATES.map(({ key, name, value }) => ({
              key,
              name,
              onSelect: () => {
                setAsking(false);
                sendAndRecord(value);
              },
            }))}
          />
        </Dialog.Frame>
      )}
    </Frame>
  );
};

interface StateProps extends PropsWithChildren, Pick<VariantProps, "box"> {
  /** The width of the step buttons of the control. */
  steps?: number;
  className?: string;
}

const State = ({ box: b, steps, className, children }: StateProps): ReactElement => {
  const style = { width: box.width(stateBox(b, steps)) };
  return (
    <div className={CSS.cls(CSS.BE("table", "control-state"), className)} style={style}>
      {children}
    </div>
  );
};

interface NumberStateProps extends Pick<
  VariantProps<table.SetpointCellConfig>,
  "cellKey" | "box" | "fill" | "stateChannel" | "stalenessTimeout" | "level"
> {
  /** The unit of the field, which the number shows in when it converts. */
  units?: string;
  /** The width of the step buttons of the control. */
  steps?: number;
  /** What the field asked for last, in the unit of the field. */
  asked?: command.Asked<number>;
  /** What a person sent last from the field, in the unit of the field. */
  sent?: command.Sent<number>;
  /** Whether the cell has no room for the number, which then only tells the wait. */
  hidden?: boolean;
}

// useNumberState draws the number that the device reports on the canvas, so a sample
// never renders the cell.
const useNumberState = ({
  cellKey,
  box: b,
  fill,
  stateChannel,
  stalenessTimeout,
  level,
  units = "",
  steps,
  asked,
  sent,
  hidden = false,
}: NumberStateProps): Readout.UseNumericReturn => {
  const t = Theming.use();
  const stateIn = hidden ? box.ZERO : stateBox(b, steps);
  return Readout.useNumeric({
    aetherKey: stateKey(cellKey),
    box: stateIn,
    telem: telem.streamChannelValue({ channel: stateChannel, units }),
    group: { width: box.width(stateIn), units, optional: true },
    fill,
    stalenessTimeout,
    look: {
      size: theme.fontSize(t, text.downLevel(level)),
      weight: STATE_WEIGHT,
      color: theme.mutedTextOn(t, fill),
    },
    location: location.CENTER_LEFT,
    side: STATE_SIDE * t.sizes.base,
    clip: true,
    asked,
    sent,
    placeholder: Readout.PLACEHOLDER,
    faded: Problem.useIsFaded(cellKey),
  });
};

interface NumberStateViewProps extends Pick<
  NumberStateProps,
  "cellKey" | "box" | "fill" | "level" | "stateChannel" | "steps"
> {
  /** What the number on the canvas reports. */
  number: Readout.UseNumericReturn;
}

// NumberState shows what belongs beside the number on the canvas.
const NumberState = ({
  cellKey,
  box: b,
  fill,
  level,
  stateChannel,
  steps,
  number: { stale, received, groupWidth, width, units },
}: NumberStateViewProps): ReactElement => {
  const t = Theming.use();
  return (
    <>
      <State box={b} steps={steps}>
        {groupWidth != null && (
          <Text.Text
            level={text.downLevel(text.downLevel(level))}
            weight={400}
            color={theme.mutedTextOn(t, fill)}
            className={CSS.BE("table", "units")}
            style={{ left: width }}
          >
            {units}
          </Text.Text>
        )}
      </State>
      <Problems
        cellKey={cellKey}
        channel={stateChannel}
        stale={stale}
        received={received}
      />
    </>
  );
};

/**
 * Setpoint is a cell that sends a number. Its field holds the last commanded number,
 * and the number that the device reports shows beside it.
 */
export const Setpoint = (
  props: VariantProps<table.SetpointCellConfig>,
): ReactElement => {
  const { commandChannel, stateChannel, level, onClickDelay, step } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  // The field, its last command, the command it sends, and the number that the device
  // reports are all in this unit.
  const { unit: units, conversion } = Readout.useUnit(commandChannel, props.units);
  const { deleted, lost, disabled, value, send } = useSettable("setpoint", {
    ...props,
    units,
  });
  const draft = Command.useDraft(value, {
    lost,
    channels: [commandChannel, stateChannel],
  });
  const widths = SETPOINT_WIDTHS[level];
  const width = box.width(props.box);
  const hasState = showsState(props, widths.state);
  // Steps never take the room of the state, so a new step cannot hide it.
  const taken = primitive.isNonZero(stateChannel) ? widths.state : widths.number;
  const hasSteps = step != null && width >= taken + stepsWidth(props);
  const steps = hasSteps ? stepsWidth(props) : 0;
  const number = useNumberState({
    ...props,
    units,
    steps,
    asked: draft.asked ?? undefined,
    sent: primitive.isZero(stateChannel) ? undefined : draft.sent,
    hidden: !hasState,
  });
  // Without its units, a converted number reads as one in the unit of the channel.
  const hasUnits = conversion != null || width - steps >= widths.units;
  return (
    <Frame
      {...props}
      variant="setpoint"
      deleted={deleted}
      wait={number.wait}
      // A copy leaves out a number that the cell has no room for.
      text={hasState ? undefined : (value?.toString() ?? "")}
      state={hasState && <NumberState {...props} steps={steps} number={number} />}
    >
      <Command.NumberField
        draft={draft}
        onSend={send}
        units={hasUnits ? units : undefined}
        step={hasSteps ? step : undefined}
        fillColor={fillColor}
        size={Component.TEXT_LEVEL_SIZES[level]}
        level={level}
        disabled={disabled}
        waiting={number.wait === "waiting"}
        onClickDelay={onClickDelay}
        className={CSS.BE("table", "field")}
      />
    </Frame>
  );
};

// Unnamed draws the number of a state that no entry names.
const Unnamed = (props: NumberStateProps): null => {
  useNumberState(props);
  return null;
};

interface OptionStateProps extends VariantProps<table.SelectCellConfig> {
  reported: Readout.UseEntryReturn;
  /** The key of the entry that the field asked for last. */
  asked?: string;
}

// OptionState shows the name of the state that the device reports. A number that no
// entry names shows as itself.
const OptionState = ({
  reported: { ready, entry, unnamed, stale },
  asked,
  ...props
}: OptionStateProps): ReactElement => {
  const { cellKey, box: b, fill } = props;
  const t = Theming.use();
  const muted = theme.mutedTextOn(t, fill);
  const agrees = command.showsCheck(asked, entry?.key, stale);
  useShownText(cellKey, entry == null ? undefined : Options.optionName(entry));
  return (
    <State box={b} className={CSS.BEM("table", "control-state", "named")}>
      {unnamed && <Unnamed {...props} level={SELECT_LEVEL} />}
      {ready && entry == null && !unnamed && (
        <Readout.Placeholder
          look={{
            size: theme.fontSize(t, text.downLevel(SELECT_LEVEL)),
            weight: STATE_WEIGHT,
          }}
          fill={fill}
        />
      )}
      {entry != null && (
        <Text.Text
          level={text.downLevel(SELECT_LEVEL)}
          weight={STATE_WEIGHT}
          overflow="fade"
          color={muted}
        >
          {Options.optionName(entry)}
        </Text.Text>
      )}
      {agrees && (
        <Icon.Check
          className={CSS.BE("table", "check")}
          color={color.hex(command.checkColor(t, fill))}
        />
      )}
    </State>
  );
};

/**
 * Select is a cell that sends one of the states of an enumeration. Its field holds the
 * last commanded state, and the state that the device reports shows beside it.
 */
export const Select = (cell: VariantProps<table.SelectCellConfig>): ReactElement => {
  const { unit: recorded } = Readout.useUnit(cell.commandChannel);
  // Units that do not convert stay, so the command fails and sends no other quantity.
  const props = { ...cell, units: cell.units || recorded };
  const {
    cellKey,
    enumeration,
    units,
    commandChannel,
    stateChannel,
    stalenessTimeout,
    onClickDelay,
  } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  // The bar has the color of the state also in a cell with no room for its name.
  const reported = Readout.useEntry({
    aetherKey: `${cellKey}-option`,
    loading: false,
    channel: stateChannel,
    enumeration,
    units,
    stalenessTimeout,
  });
  const { states: options, ready, entry, stale, received } = reported;
  const { deleted, lost, disabled, value, send } = useSettable("select", props);
  const sent = stateIndicator.optionOf(options, value);
  const draft = Command.useDraft(sent?.key ?? null, {
    lost,
    channels: [commandChannel, stateChannel],
  });
  const wait = Command.useWait({
    sent: draft.sent,
    reports: primitive.isNonZero(stateChannel),
    reported: entry?.key ?? null,
  });
  const hasBar = primitive.isNonZero(stateChannel) && Options.hasColors(options);
  const hasState = showsState(props, MIN_WIDTHS.select);
  return (
    <Frame
      {...props}
      variant="select"
      deleted={deleted}
      wait={wait}
      text={hasState || sent == null ? undefined : Options.optionName(sent)}
      state={
        hasState && (
          <OptionState {...props} reported={reported} asked={draft.asked?.value} />
        )
      }
      bar={hasBar ? <StateFill value={entry?.color} /> : undefined}
      problems={
        (hasState || hasBar) && (
          <Problems
            cellKey={cellKey}
            channel={stateChannel}
            stale={stale}
            received={received}
            unmatched={ready && received && entry == null}
          />
        )
      }
    >
      <Command.SelectField
        draft={draft}
        options={options}
        onSend={send}
        fillColor={fillColor}
        size="small"
        level={SELECT_LEVEL}
        disabled={disabled}
        waiting={wait === "waiting"}
        onClickDelay={onClickDelay}
        className={CSS.BE("table", "field")}
      />
    </Frame>
  );
};
