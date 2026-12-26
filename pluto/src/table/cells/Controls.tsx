// Copyright 2026 Synnax Labs, Inc.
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
import { box, color, location, primitive, TimeSpan } from "@synnaxlabs/x";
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
import { Cell as Base } from "@/table/cells/Cell";
import type { CellProps } from "@/table/cells/Cells";
import { StaleBadge } from "@/table/cells/StaleBadge";
import { telem } from "@/telem/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { Button as BaseButton } from "@/vis/button";
import { Command } from "@/vis/command";
import { Options } from "@/vis/options";
import { Readout } from "@/vis/readout";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { StateIndicator } from "@/vis/stateIndicator";
import { Value } from "@/vis/value";

/** @returns the key of the element that follows the state channel of a control. */
export const stateKey = (cellKey: string): string => `${cellKey}-state`;

/** The name of each control cell. */
export const CONTROL_NAMES = {
  button: "Button",
  switch: "Switch",
  setpoint: "Setpoint",
  select: "Select",
} as const satisfies Partial<Record<table.CellConfigType, string>>;

type Variant = keyof typeof CONTROL_NAMES;

/** The least width in px of a cell that shows every part of its control. */
export const MIN_WIDTHS = {
  button: 100,
  switch: 100,
  setpoint: 150,
  select: 180,
} as const satisfies Record<Variant, number>;

const COLOR = CSS.variable("symbol-color");

const PADDING = 6;
const ICON_SIZE = 20;
const STATE_PART = 0.4;

// The state takes a part of the width that the control and the icon leave. The canvas
// draws a number there, so the page takes its size from here too.
const stateBox = (cell: box.Box): box.Box => {
  const free = box.width(cell) - ICON_SIZE - 4 * PADDING;
  return box.construct(
    { x: box.left(cell) + PADDING, y: box.top(cell) },
    { width: Math.max(0, Math.round(free * STATE_PART)), height: box.height(cell) },
  );
};

interface StatefulProps extends Pick<CellProps, "box"> {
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
  deleted: boolean;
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
  const deleted = Channel.useAnyDeleted([commandChannel, stateChannel]);
  const { lost, guard } = Control.Parts.usePart(cellKey, CONTROL_NAMES[variant], [
    commandChannel,
  ]);
  return {
    deleted,
    lost,
    disabled: deleted || primitive.isZero(commandChannel),
    guard,
  };
};

interface FrameProps
  extends
    PropsWithChildren,
    Pick<
      CellProps,
      "cellKey" | "box" | "borderRadius" | "fill" | "selected" | "editable" | "onSelect"
    > {
  variant: Variant;
  deleted: boolean;
  stale?: boolean;
  /** What the cell shows before its control. */
  state?: ReactNode;
  controlRef?: (el: HTMLDivElement | null) => void;
}

// Frame holds a control, with who has control of it beside it. In edit mode a click
// selects the cell, so the control takes no press and no key.
const Frame = ({
  variant,
  cellKey,
  box: b,
  borderRadius,
  fill,
  selected,
  editable,
  onSelect,
  deleted,
  stale = false,
  state,
  controlRef,
  children,
}: FrameProps): ReactElement => (
  <Base
    cellKey={cellKey}
    box={b}
    borderRadius={borderRadius}
    fill={fill}
    selected={selected}
    onSelect={onSelect}
    className={CSS.BEM("table", "cell", "control")}
  >
    {deleted ? (
      <Channel.Deleted />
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
        {stale && <StaleBadge />}
      </>
    )}
    <Control.Parts.Icon
      part={cellKey}
      inert={editable}
      propagateClick={editable}
      room
    />
  </Base>
);

/** Button is a cell that sends a command on a press. */
export const Button = (props: CellProps<table.ButtonCellConfig>): ReactElement => {
  const { cellKey, commandChannel, mode, onClickDelay, label } = props;
  const resolve = Color.useResolve();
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
        fillColor={resolve(props.fillColor)}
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
export const Switch = (props: CellProps<table.SwitchCellConfig>): ReactElement => {
  const { cellKey, commandChannel, stateChannel, stalenessTimeout, onClickDelay } =
    props;
  const resolve = Color.useResolve();
  const { deleted, lost, disabled, guard } = useCommand("switch", props);
  const { set, value: reported } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel }),
    source: telem.streamChannelValue({ channel: commandChannel }),
  });
  const { key, stale } = StateIndicator.use({
    aetherKey: stateKey(cellKey),
    source: telem.streamChannelValue({ channel: stateChannel }),
    options: SWITCH_STATES,
    stalenessTimeout,
  });
  const state = SWITCH_STATES.find((s) => s.key === key);
  const lastSent = Command.useLastSent({
    reported: { [commandChannel]: reported },
    lost,
  });
  const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
  const [asking, setAsking] = useState(false);
  const send = guard((value: number) => {
    set(value);
    lastSent.record(commandChannel.toString(), value);
  });
  const ask = guard(() => setAsking(true));
  const handleChange = (): void => {
    const commanded = lastSent.get(commandChannel.toString());
    if (state == null || (commanded != null && commanded !== state.value)) ask();
    else send(state === ON ? OFF.value : ON.value);
  };
  const tint = color.rgbaString(resolve(props.fillColor));
  const style: CSSProperties = { [COLOR]: tint };
  return (
    <Frame
      {...props}
      variant="switch"
      deleted={deleted}
      stale={stale}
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
                send(value);
              },
            }))}
          />
        </Dialog.Frame>
      )}
    </Frame>
  );
};

interface StateProps extends PropsWithChildren, Pick<CellProps, "box"> {
  stale: boolean;
}

const State = ({ box: b, stale, children }: StateProps): ReactElement => {
  const style = { width: box.width(stateBox(b)) };
  return (
    <>
      <div className={CSS.BE("table", "control-state")} style={style}>
        {children}
      </div>
      {stale && <StaleBadge />}
    </>
  );
};

interface NumberStateProps extends Pick<
  CellProps<table.SetpointCellConfig>,
  "cellKey" | "box" | "fill" | "stateChannel" | "stalenessTimeout" | "level"
> {}

// NumberState draws the number that the device reports on the canvas, so a sample never
// renders the cell.
const NumberState = ({
  cellKey,
  box: b,
  fill,
  stateChannel,
  stalenessTimeout,
  level,
}: NumberStateProps): ReactElement => {
  const { stale } = Value.use({
    aetherKey: stateKey(cellKey),
    box: stateBox(b),
    telem: telem.streamChannelValue({ channel: stateChannel }),
    fill,
    stalenessTimeout,
    level,
    location: location.CENTER,
    clip: true,
    placeholder: Readout.PLACEHOLDER,
  });
  return <State box={b} stale={stale} />;
};

/**
 * Setpoint is a cell that sends a number. Its field holds the last commanded number,
 * and the number that the device reports shows beside it.
 */
export const Setpoint = (props: CellProps<table.SetpointCellConfig>): ReactElement => {
  const { cellKey, commandChannel, units, level, onClickDelay } = props;
  const resolve = Color.useResolve();
  const { deleted, disabled, guard } = useCommand("setpoint", props);
  const { set, value } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel }),
    source: telem.streamChannelValue({ channel: commandChannel }),
  });
  return (
    <Frame
      {...props}
      variant="setpoint"
      deleted={deleted}
      state={showsState(props, MIN_WIDTHS.setpoint) && <NumberState {...props} />}
    >
      <Command.NumberField
        value={value}
        onSend={guard(set)}
        units={box.width(props.box) < MIN_WIDTHS.setpoint ? undefined : units}
        fillColor={resolve(props.fillColor)}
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

// OptionState shows the name of the state that the device reports. A number that no
// entry names shows as itself.
const OptionState = (props: CellProps<table.SelectCellConfig>): ReactElement => {
  const { cellKey, box: b, fill, stateChannel, enumeration, stalenessTimeout } = props;
  const t = Theming.use();
  const { ready, entry, unnamed, stale } = Readout.useEntry({
    aetherKey: `${cellKey}-option`,
    loading: false,
    channel: stateChannel,
    enumeration,
    stalenessTimeout,
  });
  if (unnamed) return <NumberState {...props} level="h5" />;
  return (
    <State box={b} stale={stale}>
      {ready && entry == null && <Readout.Placeholder level="h5" fill={fill} />}
      {entry != null && (
        <Text.Text
          level="h5"
          overflow="fade"
          color={theme.textOn(t, t.colors.gray.l11, fill)}
        >
          {Options.optionName(entry)}
        </Text.Text>
      )}
    </State>
  );
};

/**
 * Select is a cell that sends one of the states of an enumeration. Its field holds the
 * last commanded state, and the state that the device reports shows beside it.
 */
export const Select = (props: CellProps<table.SelectCellConfig>): ReactElement => {
  const { cellKey, commandChannel, enumeration, onClickDelay } = props;
  const resolve = Color.useResolve();
  const { states: options } = Options.use(enumeration);
  const { deleted, disabled, guard } = useCommand("select", props);
  const { set, value } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: control.setChannelValue({ channel: commandChannel }),
    source: telem.streamChannelValue({ channel: commandChannel }),
  });
  return (
    <Frame
      {...props}
      variant="select"
      deleted={deleted}
      state={showsState(props, MIN_WIDTHS.select) && <OptionState {...props} />}
    >
      <Command.SelectField
        value={options.find((o) => o.value === value)?.key ?? null}
        options={options}
        onSend={guard(set)}
        fillColor={resolve(props.fillColor)}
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
