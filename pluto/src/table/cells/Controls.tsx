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
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, location, primitive, text, TimeSpan } from "@synnaxlabs/x";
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
import { Content } from "@/table/cells/Cell";
import type { VariantProps } from "@/table/cells/Cells";
import { useEditable } from "@/table/cells/editable";
import { Problems } from "@/table/cells/Problems";
import { useShownText } from "@/table/cells/shownText";
import { telem } from "@/telem/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { Button as BaseButton } from "@/vis/button";
import { Command } from "@/vis/command";
import { Options } from "@/vis/options";
import { Problem } from "@/vis/problem";
import { Readout } from "@/vis/readout";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { StateIndicator } from "@/vis/stateIndicator";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { Value } from "@/vis/value";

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

// How the state beside a select draws.
const STATE_LEVEL = "h5";
const STATE_WEIGHT = 450;

/** The least width in px of a cell that shows every part of its control. */
export const MIN_WIDTHS = {
  button: 100,
  switch: 100,
  select: 180,
} as const satisfies Partial<Record<Variant, number>>;

interface SetpointWidths {
  /** The least width that shows the units, beside a number such as 1000.5. */
  units: number;
  /**
   * The least width that shows the state too. It holds such a number whole, also while
   * a person types it beside Set.
   */
  state: number;
}

/** The least widths in px of a setpoint, by the size of its text. */
export const SETPOINT_WIDTHS: Record<text.Level, SetpointWidths> = {
  tiny: { units: 140, state: 230 },
  small: { units: 140, state: 230 },
  p: { units: 170, state: 240 },
  h5: { units: 170, state: 240 },
  h4: { units: 180, state: 270 },
  h3: { units: 210, state: 320 },
  h2: { units: 240, state: 370 },
  h1: { units: 270, state: 420 },
};

const COLOR = CSS.variable("symbol-color");

const PADDING = 6;
const ICON_SIZE = 20;
const STATE_PART = 0.4;

// The state takes a part of the width that the control and the icon leave. The canvas
// draws a number there, so the page takes its size from here too.
const stateBox = (cell: box.Box): box.Box => {
  const free = box.width(cell) - ICON_SIZE - 4 * PADDING;
  return box.construct(
    { x: PADDING, y: 0 },
    { width: Math.max(0, Math.round(free * STATE_PART)), height: box.height(cell) },
  );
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
  const { cellKey, commandChannel, units } = props;
  const command = useCommand(variant, props);
  const { set, value } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel, units }),
    source: telem.streamChannelValue({
      channel: commandChannel,
      units,
      // A person reads this number only in a setpoint.
      shortest: variant === "setpoint",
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
  /** The problems of the state, when no state shows before the control. */
  problems?: ReactNode;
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
            )}
            inert={editable}
          >
            {children}
          </div>
          {problems}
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

/** Button is a cell that sends a command on a press. */
export const Button = (props: VariantProps<table.ButtonCellConfig>): ReactElement => {
  const { cellKey, commandChannel, mode, onClickDelay, label } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  const { deleted, disabled, guard } = useCommand("button", props);
  const handlers = BaseButton.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel }),
    mode,
    guard,
  });
  return (
    <Frame {...props} variant="button" deleted={deleted}>
      <BaseButton.Button
        {...handlers}
        mode={mode}
        onClickDelay={onClickDelay}
        fillColor={fillColor}
        size="small"
        full="x"
        justify="center"
        disabled={disabled}
      >
        <Text.Text level="small" color="inherit" overflow="fade">
          {label || CONTROL_NAMES.button}
        </Text.Text>
      </BaseButton.Button>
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
  const lastSent = Command.useLastSent({ reported: { [channel]: value }, lost });
  const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
  const [asking, setAsking] = useState(false);
  const ask = guard(() => setAsking(true));
  const sendAndRecord = (v: number): void => {
    if (send(v)) lastSent.record(channel, v);
  };
  const handleChange = (): void => {
    const newest = lastSent.get(channel);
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

interface StateProps extends PropsWithChildren, Pick<VariantProps, "box"> {}

const State = ({ box: b, children }: StateProps): ReactElement => {
  const style = { width: box.width(stateBox(b)) };
  return (
    <div className={CSS.BE("table", "control-state")} style={style}>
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
}: NumberStateProps): Value.UseReturn => {
  const t = Theming.use();
  return Value.use({
    aetherKey: stateKey(cellKey),
    box: stateBox(b),
    telem: telem.streamChannelValue({ channel: stateChannel, units }),
    group: { width: box.width(stateBox(b)), units, optional: true },
    fill,
    stalenessTimeout,
    look: { size: theme.fontSize(t, level), weight: 400 },
    location: location.CENTER,
    clip: true,
    placeholder: Readout.PLACEHOLDER,
    faded: Problem.useIsFaded(cellKey),
  });
};

const NumberState = (props: NumberStateProps): ReactElement => {
  const { cellKey, box: b, fill, level, stateChannel } = props;
  const { stale, received, groupWidth, width, units } = useNumberState(props);
  const t = Theming.use();
  return (
    <>
      <State box={b}>
        {groupWidth != null && (
          <Text.Text
            level={text.downLevel(level)}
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
  const { commandChannel, level, onClickDelay } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  // The field, its last command, the command it sends, and the number that the device
  // reports are all in this unit.
  const { unit: units, conversion } = Readout.useUnit(commandChannel, props.units);
  const { deleted, disabled, value, send } = useSettable("setpoint", {
    ...props,
    units,
  });
  const widths = SETPOINT_WIDTHS[level];
  const hasState = showsState(props, widths.state);
  // Without its units, a converted number reads as one in the unit of the channel.
  const hasUnits = conversion != null || box.width(props.box) >= widths.units;
  return (
    <Frame
      {...props}
      variant="setpoint"
      deleted={deleted}
      text={hasState ? undefined : value?.toString()}
      state={hasState && <NumberState {...props} units={units} />}
    >
      <Command.NumberField
        value={value}
        onSend={send}
        units={hasUnits ? units : undefined}
        fillColor={fillColor}
        size={Component.TEXT_LEVEL_SIZES[level]}
        level={level}
        disabled={disabled}
        onClickDelay={onClickDelay}
        className={CSS.BE("table", "field")}
        compact
      />
    </Frame>
  );
};

// Unnamed draws the number of a state that no entry names. It reports no problem, as
// OptionState does.
const Unnamed = (props: NumberStateProps): null => {
  useNumberState(props);
  return null;
};

// OptionState shows the name of the state that the device reports. A number that no
// entry names shows as itself.
const OptionState = (props: VariantProps<table.SelectCellConfig>): ReactElement => {
  const { cellKey, box: b, fill, stateChannel, enumeration, stalenessTimeout } = props;
  const t = Theming.use();
  const { ready, entry, unnamed, stale, received } = Readout.useEntry({
    aetherKey: `${cellKey}-option`,
    loading: false,
    channel: stateChannel,
    enumeration,
    stalenessTimeout,
  });
  useShownText(cellKey, entry == null ? undefined : Options.optionName(entry));
  return (
    <>
      <State box={b}>
        {unnamed && <Unnamed {...props} level={STATE_LEVEL} />}
        {ready && entry == null && !unnamed && (
          <Readout.Placeholder
            look={{ size: theme.fontSize(t, STATE_LEVEL), weight: STATE_WEIGHT }}
            fill={fill}
          />
        )}
        {entry != null && (
          <Text.Text
            level={STATE_LEVEL}
            weight={STATE_WEIGHT}
            overflow="fade"
            color={theme.textOn(t, t.colors.gray.l11, fill)}
          >
            {Options.optionName(entry)}
          </Text.Text>
        )}
      </State>
      <Problems
        cellKey={cellKey}
        channel={stateChannel}
        stale={stale}
        received={received}
        unmatched={ready && received && entry == null}
      />
    </>
  );
};

/**
 * Select is a cell that sends one of the states of an enumeration. Its field holds the
 * last commanded state, and the state that the device reports shows beside it.
 */
export const Select = (props: VariantProps<table.SelectCellConfig>): ReactElement => {
  const { enumeration, onClickDelay } = props;
  const [fillColor] = Color.useValues([props.fillColor]);
  const { states: options } = Options.use(enumeration);
  const { deleted, disabled, value, send } = useSettable("select", props);
  const sent = stateIndicator.optionOf(options, value);
  const hasState = showsState(props, MIN_WIDTHS.select);
  return (
    <Frame
      {...props}
      variant="select"
      deleted={deleted}
      text={hasState || sent == null ? undefined : Options.optionName(sent)}
      state={hasState && <OptionState {...props} />}
    >
      <Command.SelectField
        value={sent?.key ?? null}
        options={options}
        onSend={send}
        fillColor={fillColor}
        size="small"
        level="h5"
        disabled={disabled}
        onClickDelay={onClickDelay}
        className={CSS.BE("table", "field")}
        compact
      />
    </Frame>
  );
};
