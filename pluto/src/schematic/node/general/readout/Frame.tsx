// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type ReactElement, type ReactNode, useRef } from "react";

import { Keepout } from "@/schematic/keepout";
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
  /** Set when the Core deleted the channel. */
  deleted: boolean;
}

export interface FrameProps
  extends
    Pick<
      KindProps,
      | "nodeKey"
      | "name"
      | "onNameChange"
      | "onConfigChange"
      | "selected"
      | "config"
      | "deleted"
    >,
    Pick<
      Primitive.BoxProps,
      | "width"
      | "minWidth"
      | "names"
      | "units"
      | "strokeColor"
      | "fillColor"
      | "strip"
      | "contentRef"
    > {
  stale: boolean;
  /** Set when the content cannot be told. A deleted channel has its own badge. */
  unknown?: boolean;
  children?: ReactNode;
}

/** Frame is what every kind of content shares: the label, the badges, and the box. */
export const Frame = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: { label, places, level, inlineSize, orientation },
  deleted,
  stale,
  unknown = false,
  width,
  minWidth,
  names,
  units,
  strokeColor,
  fillColor,
  strip,
  contentRef,
  children,
}: FrameProps): ReactElement => {
  const reading = useRef<HTMLDivElement>(null);
  // The default width of a number and the names of an entry load after the box mounts.
  Keepout.useRefit(nodeKey, minWidth == null ? null : (names ?? []).join("\n"));
  // The content can widen the box past inlineSize, so a drag starts from what it draws.
  const resize = Grid.useInlineResize(
    inlineSize ?? Primitive.DEFAULT_WIDTH,
    (inlineSize) => onConfigChange({ inlineSize }),
    () => reading.current?.offsetWidth ?? inlineSize ?? Primitive.DEFAULT_WIDTH,
  );
  return (
    <Grid.Grid
      editable={selected}
      nodeKey={nodeKey}
      places={places}
      onPlacesChange={onConfigChange}
      allowRotate={false}
      {...resize}
    >
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
      <Indicator.Corner stale={stale} unknown={unknown && !deleted} />
      {deleted && <Deleted.Item />}
      <Primitive.Readout
        level={level}
        orientation={orientation}
        width={width}
        minWidth={minWidth}
        names={names}
        units={units}
        strokeColor={strokeColor}
        fillColor={fillColor}
        strip={strip}
        contentRef={contentRef}
        readingRef={reading}
      >
        {children}
      </Primitive.Readout>
    </Grid.Grid>
  );
};
