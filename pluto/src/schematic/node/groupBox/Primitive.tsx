// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/groupBox/groupBox.css";

import { Text } from "@synnaxlabs/lyra/text";
import { box, color, xy } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useRef } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { Label } from "@/schematic/node/common/label";
import {
  BORDER_RADIUS,
  type Config,
  type Container,
  isContainer,
  paddingOf,
} from "@/schematic/node/groupBox/config";
import { Face } from "@/schematic/node/groupBox/Face";
import { fitsNames, labelOf } from "@/schematic/node/groupBox/frame";
import { roundedRun } from "@/schematic/node/groupBox/outline";
import { useFrame, type UseFrameReturn } from "@/schematic/node/groupBox/useFrame";
import { Wall } from "@/schematic/node/groupBox/Wall";

export interface PrimitiveProps<C extends Config = Config> extends PropsWithChildren {
  nodeKey: string;
  config: C;
  name: string;
  /** position is where the group sits in its diagram. */
  position?: xy.XY;
  className?: string;
  onConfigChange: (config: Partial<Config>) => void;
  onNameChange: (name: string) => void;
}

/** BORDER is the width of the border of a frame, which draws inside it. */
const BORDER = 1;

interface FrameLabelProps extends Pick<
  PrimitiveProps,
  "config" | "name" | "onConfigChange" | "onNameChange"
> {}

const FrameLabel = ({
  config,
  name,
  onConfigChange,
  onNameChange,
}: FrameLabelProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  Keepout.useObserve(ref);
  const { top, left, right } = paddingOf(config);
  return (
    <div
      className={CSS.BE("group-box", "label-place")}
      style={{ top: top - BORDER, left: left - BORDER, right: right - BORDER }}
    >
      <Label.Body
        ref={ref}
        className={Keepout.LABEL_CLASS}
        config={config.label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
    </div>
  );
};

interface FramedProps extends Omit<PrimitiveProps, "position"> {
  frame: UseFrameReturn;
  position: xy.XY;
}

// Framed draws the look of a group and its label, in a frame that starts above the
// stored position by the room of the label.
const Framed = ({
  nodeKey,
  config,
  frame: { box: b, measuring },
  position,
  className,
  children,
  ...rest
}: FramedProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const { x, y } = xy.sub(box.topLeft(b), position);
  const { width, height } = box.dims(b);
  Keepout.useRemeasure(ref, `${x} ${y}`);
  const resolve = Color.useResolve();
  const { fillColor, strokeColor, borderRadius = BORDER_RADIUS } = config;
  const fill = resolve(fillColor);
  return (
    <div
      className={CSS.cls(CSS.B("group-box"), CSS.BM("group-box", "framed"))}
      style={{ width: x + width, height: y + height }}
    >
      <div
        ref={ref}
        className={CSS.cls(className, Keepout.FRAME_CLASS)}
        style={{
          left: x,
          top: y,
          width,
          height,
          borderRadius,
          borderColor: color.cssString(resolve(strokeColor)),
          visibility: measuring ? "hidden" : undefined,
        }}
      >
        {labelOf(config, rest.name) !== "" && <FrameLabel config={config} {...rest} />}
        {children}
      </div>
      {fill != null && !measuring && (
        <Face
          nodeKey={nodeKey}
          box={b}
          shapes={[{ fill, runs: [roundedRun(box.dims(b), borderRadius)] }]}
        />
      )}
    </div>
  );
};

// Fitted draws the box of a group around its members as they draw now.
const Fitted = ({ position, ...props }: PrimitiveProps): ReactElement | null => {
  const { nodeKey, config, name, className, children } = props;
  const frame = useFrame({ nodeKey, config, name });
  if (frame == null) return null;
  if (fitsNames(config))
    return (
      <Framed {...props} frame={frame} position={position ?? box.topLeft(frame.box)} />
    );
  return (
    <div
      className={CSS.cls(className, CSS.B("group-box"))}
      style={{ ...box.dims(frame.box) }}
    >
      {children}
    </div>
  );
};

const Walled = ({
  nodeKey,
  config: { wall },
  name,
  position,
  className,
  children,
}: PrimitiveProps<Container>): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  Keepout.useRemeasure(ref, name);
  return (
    <div
      ref={ref}
      className={CSS.cls(className, CSS.B("group-box"))}
      style={{ width: wall.dimensions.width, height: wall.dimensions.height }}
    >
      <Wall wall={wall} nodeKey={nodeKey} position={position} />
      {name !== "" && (
        <Text.Text level="h5" className={Keepout.NAME_CLASS}>
          {name}
        </Text.Text>
      )}
      {children}
    </div>
  );
};

/**
 * Primitive draws a group. A group fits what its parts draw rather than a stored size,
 * with its label and its look. A container takes the size of its wall, and draws its
 * name above the wall, as a symbol draws its label.
 */
export const Primitive = ({ config, ...rest }: PrimitiveProps): ReactElement =>
  isContainer(config) ? (
    <Walled config={config} {...rest} />
  ) : (
    <Fitted config={config} {...rest} />
  );
