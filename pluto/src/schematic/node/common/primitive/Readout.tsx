// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/primitive/Readout.css";

import type { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import type { text as xText, xy } from "@synnaxlabs/x";
import type { ReactElement, ReactNode, Ref, RefCallback } from "react";

import { CSS } from "@/css";
import type { text } from "@/text/aether";

const HEIGHT_RATIO = 0.72;
const WEIGHT = 450;

/** @returns the height of a readout under a field of the given size. */
export const readoutHeight = (size: Component.Size): number =>
  Math.round(Component.HEIGHTS[size] * HEIGHT_RATIO);

/**
 * The text level of a readout under a field of each size: the largest level whose line
 * height fits the readout.
 */
export const READOUT_LEVELS: Record<Component.Size, xText.Level> = {
  tiny: "tiny",
  small: "small",
  medium: "p",
  large: "h4",
  huge: "h3",
};

/** @returns how the canvas draws the value of a readout under a field of a size. */
export const readoutLook = (t: theme.Theme, size: Component.Size): text.Look => ({
  size: theme.fontSize(t, READOUT_LEVELS[size]),
  weight: WEIGHT,
  color: t.colors.gray.l9,
});

export interface ReadoutProps {
  size: Component.Size;
  value?: ReactNode;
  /** agrees shows a check after a value that is what a person asked for. */
  agrees?: boolean;
  units?: string;
  /** valueRef receives the value cell, so a value drawn on the canvas can fit it. */
  valueRef?: Ref<HTMLParagraphElement>;
}

/** The props of a hook that draws the value of a channel in a readout. */
export interface UseReadoutProps {
  nodeKey: string;
  position?: xy.XY;
  channel: channel.Key;
  size: Component.Size;
  stalenessTimeout?: number;
}

export interface UseReadoutReturn {
  stale: boolean;
  received: boolean;
  /** valueRef receives the value cell of the readout. */
  valueRef: RefCallback<HTMLParagraphElement>;
}

/**
 * Readout stacks under a field and shows the value that a device reports, quieter than
 * the value that a person sets.
 */
export const Readout = ({
  size,
  value,
  agrees = false,
  units,
  valueRef,
}: ReadoutProps): ReactElement => {
  const level = READOUT_LEVELS[size];
  return (
    <div
      className={CSS.B("symbol-readout-tray")}
      style={{
        height: readoutHeight(size),
        fontSize: `var(--pluto-${level}-size)`,
      }}
    >
      <Text.Text
        ref={valueRef}
        level={level}
        variant="numeric"
        overflow="fade"
        color={9}
        weight={WEIGHT}
        className={CSS.cls(
          CSS.BE("symbol-readout-tray", "value"),
          value == null && CSS.BEM("symbol-readout-tray", "value", "drawn"),
        )}
      >
        {value}
      </Text.Text>
      {agrees && <Icon.Check className={CSS.BE("symbol-readout-tray", "check")} />}
      {units != null && units.length > 0 && (
        <Text.Text level={level} color={9}>
          {units}
        </Text.Text>
      )}
    </div>
  );
};
