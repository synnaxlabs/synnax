// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/orientation/select.css";

import { Button as BaseButton } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import type { Input } from "@synnaxlabs/lyra/input";
import type { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";

export interface Value {
  inner: location.Outer;
  outer: location.Location;
}

/** A value whose outer location is absent while the selected items differ in it. */
export interface MixedValue extends Omit<Value, "outer"> {
  outer?: location.Location;
}

export interface SelectProps
  extends Input.Control<MixedValue, Value>, Omit<Flex.BoxProps, "value" | "onChange"> {
  showOuterCenter?: boolean;
  hideInner?: boolean;
}

// A pick of an inner location keeps the outer one, so it waits for an outer pick.
const merge = (value: MixedValue, next: Partial<Value>): Value | null => {
  const outer = next.outer ?? value.outer;
  return outer == null ? null : { ...value, ...next, outer };
};

export const Select = ({
  value,
  showOuterCenter = false,
  hideInner,
  onChange,
}: SelectProps): ReactElement => {
  const { outer } = value;
  const handleChange = (next: Partial<Value>) => () => {
    const merged = merge(value, next);
    if (merged != null) onChange(merged);
  };

  return (
    <Flex.Box
      className={CSS.B("select", "orientation")}
      align="center"
      justify="center"
      gap="tiny"
    >
      <Button
        selected={outer === "top"}
        onClick={handleChange({ outer: "top" })}
        tooltip="Above"
      />
      <Flex.Box x align="center" justify="center" gap="tiny">
        <Button
          selected={outer === "left"}
          onClick={handleChange({ outer: "left" })}
          tooltip="Left"
        />
        <Internal
          hideInner={hideInner}
          value={value}
          onChange={onChange}
          showOuterCenter={showOuterCenter}
        />
        <Button
          selected={outer === "right"}
          onClick={handleChange({ outer: "right" })}
          tooltip="Right"
        />
      </Flex.Box>
      <Button
        selected={outer === "bottom"}
        onClick={handleChange({ outer: "bottom" })}
        tooltip="Below"
      />
    </Flex.Box>
  );
};

const Internal = ({
  value,
  onChange,
  className,
  hideInner = false,
  showOuterCenter = false,
  ...rest
}: SelectProps): ReactElement => {
  const { inner } = value;
  const handleChange = (next: Partial<Value>) => () => {
    const merged = merge(value, next);
    if (merged != null) onChange(merged);
  };
  const hiddenInnerClass = hideInner && CSS.M("hidden-inner");
  const content = showOuterCenter ? (
    <Button
      selected={value.outer === "center"}
      onClick={handleChange({ outer: "center" })}
      tooltip="Center"
    />
  ) : (
    <>
      <Button
        disabled={hideInner}
        className={CSS.cls(CSS.dir("y"), hiddenInnerClass)}
        selected={inner === "top"}
        onClick={handleChange({ inner: "top" })}
        tooltip={hideInner ? undefined : "Top"}
      />
      <Flex.Box x align="center" justify="center">
        <Button
          disabled={hideInner}
          className={CSS.cls(hiddenInnerClass)}
          selected={inner === "left"}
          onClick={handleChange({ inner: "left" })}
          tooltip={hideInner ? undefined : "Left"}
        />
        <Button
          disabled={hideInner}
          className={CSS.cls(hiddenInnerClass)}
          selected={inner === "right"}
          onClick={handleChange({ inner: "right" })}
          tooltip={hideInner ? undefined : "Right"}
        />
      </Flex.Box>
      <Button
        disabled={hideInner}
        className={CSS.cls(CSS.dir("y"), hiddenInnerClass)}
        selected={inner === "bottom"}
        onClick={handleChange({ inner: "bottom" })}
        tooltip={hideInner ? undefined : "Bottom"}
      />
    </>
  );
  return (
    <Flex.Box
      className={CSS.cls(
        className,
        CSS.BE("select-orientation", "inner"),
        showOuterCenter && CSS.M("show-outer-center"),
      )}
      y
      align="center"
      justify="center"
      empty
      {...rest}
    >
      {content}
    </Flex.Box>
  );
};

export interface ButtonProps extends Omit<BaseButton.ButtonProps, "children"> {
  selected: boolean;
}

export const Button = ({ selected, className, ...rest }: ButtonProps): ReactElement => (
  <BaseButton.Button
    variant={selected ? "outlined" : "text"}
    className={CSS.cls(
      className,
      CSS.BE("select-orientation", "btn"),
      CSS.selected(selected),
    )}
    size="tiny"
    {...rest}
  >
    <div className={CSS.BE("select-orientation", "bar")} />
  </BaseButton.Button>
);
