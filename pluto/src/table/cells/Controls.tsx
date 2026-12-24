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
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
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
import { Control } from "@/telem/control";
import { Button as BaseButton } from "@/vis/button";
import { Command } from "@/vis/command";
import { Options } from "@/vis/options";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { Staleness } from "@/vis/staleness";
import { staleness } from "@/vis/staleness/aether";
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
  setpoint: 150,
  select: 180,
} as const satisfies Partial<Record<Variant, number>>;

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
  disabled?: boolean;
}

interface UseCommandReturn {
  deleted: boolean;
  disabled: boolean;
  guard: Control.Parts.Guard;
}

// Registers the command of a cell with the control of the table.
const useCommand = (
  variant: Variant,
  { cellKey, commandChannel, stateChannel = 0, disabled = false }: UseCommandProps,
): UseCommandReturn => {
  const deleted = Channel.useAnyDeleted([commandChannel, stateChannel]);
  const { guard } = Control.Parts.usePart(
    cellKey,
    CONTROL_NAMES[variant],
    disabled ? [] : [commandChannel],
  );
  return {
    deleted,
    disabled: disabled || deleted || primitive.isZero(commandChannel),
    guard,
  };
};

interface FrameProps
  extends
    PropsWithChildren,
    Pick<CellProps, "cellKey" | "box" | "selected" | "editable" | "onSelect"> {
  variant: Variant;
  deleted: boolean;
  fillColor?: color.Color;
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
  selected,
  editable,
  onSelect,
  deleted,
  fillColor,
  state,
  controlRef,
  children,
}: FrameProps): ReactElement => {
  const handleSelect = (e: React.MouseEvent) => onSelect(cellKey, e);
  const style: CSSProperties = {
    width: box.width(b),
    [COLOR]: color.rgbaString(fillColor),
  };
  return (
    <Base
      id={cellKey}
      selected={selected}
      height={box.height(b)}
      onClick={handleSelect}
      onContextMenu={handleSelect}
      style={style}
      className={CSS.cls(
        Menu.CONTEXT_TARGET,
        selected && Menu.CONTEXT_SELECTED,
        CSS.BEM("table", "cell", "control"),
      )}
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
};

/** Button is a cell that sends a command on a press. */
export const Button = (props: CellProps<table.ButtonCellConfig>): ReactElement => {
  const { cellKey, commandChannel, mode, onClickDelay, label } = props;
  const resolve = Color.useResolve();
  const { guard, ...rest } = useCommand("button", props);
  const { deleted, disabled } = rest;
  const handlers = BaseButton.use({
    aetherKey: cellKey,
    sink: Command.booleanSink(commandChannel),
    mode,
    guard,
  });
  return (
    <Frame {...props} fillColor={undefined} variant="button" deleted={deleted}>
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
const SWITCH_STATES: Options.State[] = [ON, OFF];

/**
 * Switch is a cell that turns a device on and off. It shows what the device reports and
 * never what was sent. A click asks for the value when the device reports neither side,
 * or does not follow the last command.
 */
export const Switch = (props: CellProps<table.SwitchCellConfig>): ReactElement => {
  const { cellKey, commandChannel, stateChannel, stalenessTimeout, onClickDelay } =
    props;
  const resolve = Color.useResolve();
  const { deleted, disabled, guard } = useCommand("switch", props);
  const { set, value: commanded } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: Command.numberSink(commandChannel),
    source: Value.numberSource({ channel: commandChannel }),
  });
  const { key, stale } = StateIndicator.use({
    aetherKey: stateKey(cellKey),
    source: Value.numberSource({ channel: stateChannel }),
    options: SWITCH_STATES,
    stalenessTimeout,
  });
  const state = SWITCH_STATES.find((s) => s.key === key);
  const pending = state != null && commanded != null && commanded !== state.value;
  const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
  const [asking, setAsking] = useState(false);
  const send = guard(set);
  const ask = guard(() => setAsking(true));
  const handleChange = (): void => {
    if (state == null || pending) ask();
    else send(state === ON ? OFF.value : ON.value);
  };
  return (
    <Frame
      {...props}
      variant="switch"
      deleted={deleted}
      fillColor={resolve(props.fillColor)}
      controlRef={setAnchor}
    >
      {stale && <Staleness.Badge />}
      <Input.Switch
        aria-label={CONTROL_NAMES.switch}
        value={state === ON}
        indeterminate={state == null}
        onChange={handleChange}
        onClickDelay={new TimeSpan(onClickDelay)}
        disabled={disabled}
        className={CSS.cls(
          CSS.BE("table", "switch"),
          props.fillColor != null && CSS.M("colored"),
          pending && CSS.M("waiting"),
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

interface StateProps extends PropsWithChildren, Pick<CellProps, "box"> {}

const State = ({ box: b, children }: StateProps): ReactElement => {
  const style = { width: box.width(stateBox(b)) };
  return (
    <div className={CSS.BE("table", "control-state")} style={style}>
      {children}
    </div>
  );
};

interface NumberStateProps extends Pick<
  CellProps<table.SetpointCellConfig>,
  "cellKey" | "box" | "stateChannel" | "stalenessTimeout" | "level"
> {}

// NumberState draws the number that the device reports on the canvas, so a sample never
// renders the cell.
const NumberState = ({
  cellKey,
  box: b,
  stateChannel,
  stalenessTimeout,
  level,
}: NumberStateProps): ReactElement => {
  const theme = Theming.use();
  Value.use({
    aetherKey: stateKey(cellKey),
    box: stateBox(b),
    telem: Value.stringSource({ channel: stateChannel }),
    color: theme.colors.gray.l11,
    stalenessColor: Staleness.resolveColor(undefined, theme),
    stalenessTimeout,
    level,
    location: location.CENTER,
    clip: true,
  });
  return <State box={b} />;
};

/**
 * Setpoint is a cell that sends a number. Its field holds the last commanded number, and
 * the number that the device reports shows beside it.
 */
export const Setpoint = (props: CellProps<table.SetpointCellConfig>): ReactElement => {
  const { cellKey, commandChannel, units, level, onClickDelay } = props;
  const resolve = Color.useResolve();
  const { deleted, disabled, guard } = useCommand("setpoint", props);
  const { set, value } = BaseSetpoint.use({
    aetherKey: cellKey,
    sink: Command.numberSink(commandChannel),
    source: Value.numberSource({ channel: commandChannel }),
  });
  return (
    <Frame
      {...props}
      variant="setpoint"
      deleted={deleted}
      fillColor={undefined}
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

interface OptionStateProps
  extends
    Pick<
      CellProps<table.SelectCellConfig>,
      "cellKey" | "box" | "stateChannel" | "stalenessTimeout"
    >,
    Pick<Command.SelectFieldProps, "options"> {}

const OptionState = ({
  cellKey,
  box: b,
  stateChannel,
  stalenessTimeout,
  options,
}: OptionStateProps): ReactElement => {
  const theme = Theming.use();
  const { key, stale } = StateIndicator.use({
    aetherKey: stateKey(cellKey),
    source: Value.numberSource({ channel: stateChannel }),
    options,
    stalenessTimeout,
  });
  const option = options.find((o) => o.key === key);
  const style = { opacity: stale ? staleness.OPACITY : undefined };
  return (
    <State box={b}>
      <Text.Text
        level="h5"
        overflow="fade"
        color={stale ? Staleness.resolveColor(undefined, theme) : 11}
        style={style}
      >
        {option == null ? "-" : Options.optionName(option)}
      </Text.Text>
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
    sink: Command.numberSink(commandChannel),
    source: Value.numberSource({ channel: commandChannel }),
  });
  return (
    <Frame
      {...props}
      variant="select"
      deleted={deleted}
      fillColor={undefined}
      state={
        showsState(props, MIN_WIDTHS.select) && (
          <OptionState {...props} options={options} />
        )
      }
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
