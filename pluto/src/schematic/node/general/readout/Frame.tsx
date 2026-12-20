// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useCombinedRefs } from "@synnaxlabs/lyra/hooks";
import type { color } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, type Ref, useRef } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import type { NodeProps } from "@/schematic/node/spec";

/** The props of each kind of content: a number, text, and the name of an entry. */
export interface KindProps extends NodeProps<schematic.ReadoutNodeConfig> {
  /** Set while the data type of the channel loads, which leaves the box empty. */
  loading: boolean;
  /** Set when the data type of the channel cannot be read. */
  unreadable: boolean;
}

export interface FrameProps
  extends
    Pick<
      KindProps,
      "nodeKey" | "name" | "onNameChange" | "onConfigChange" | "selected" | "config"
    >,
    Pick<Primitive.BoxProps, "width" | "names" | "units" | "fillColor"> {
  stale: boolean;
  /** Set when the content cannot be told. A deleted channel has its own badge. */
  unknown?: boolean;
  /** The color of the entry that shows. It replaces the stroke and the fill. */
  entryColor?: color.Color;
  contentRef?: Ref<HTMLDivElement>;
  children?: ReactNode;
}

/** Frame is what every kind of content shares: the label, the badges, and the box. */
export const Frame = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: { label, channel, level, strokeColor, inlineSize, orientation },
  stale,
  unknown = false,
  width,
  names,
  units,
  entryColor,
  fillColor,
  contentRef,
  children,
}: FrameProps): ReactElement => {
  const resolve = Color.useResolve();
  const deleted = Channel.useDeleted(channel);
  const content = useRef<HTMLDivElement>(null);
  // The content can widen the box past inlineSize, so a drag starts from what it draws.
  const resize = Grid.useInlineResize(
    inlineSize,
    (inlineSize) => onConfigChange({ inlineSize }),
    () => content.current?.offsetWidth ?? inlineSize,
  );
  const ref = useCombinedRefs(content, contentRef);
  return (
    <Grid.Grid editable={selected} nodeKey={nodeKey} allowRotate={false} {...resize}>
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
      <Indicator.Slot stale={stale} unknown={unknown && !deleted} />
      {deleted && <Deleted.Item />}
      <Primitive.Readout
        level={level}
        orientation={orientation}
        width={width}
        names={names}
        units={units}
        strokeColor={entryColor ?? resolve(strokeColor)}
        fillColor={entryColor == null ? fillColor : undefined}
        contentRef={ref}
      >
        {children}
      </Primitive.Readout>
    </Grid.Grid>
  );
};
