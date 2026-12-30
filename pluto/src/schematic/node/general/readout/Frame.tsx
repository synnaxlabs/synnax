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
import { Grid } from "@/schematic/node/common/grid";
import { Shell } from "@/schematic/node/common/shell";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import type { text } from "@/text/aether";

/** The props of each kind of content: a number, text, and the name of an entry. */
export interface KindProps extends NodeProps<schematic.ReadoutNodeConfig> {
  /** How the content draws. Its color is absent when the theme picks it. */
  look: text.Look;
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
      | "look"
    >,
    Pick<Shell.ShellProps, "deleted">,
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
  /** Whether the channel stopped sending. */
  stale: boolean;
  /** Whether the channel has sent nothing yet. */
  missing: boolean;
  /** Whether the value of the channel names no entry. */
  unmatched?: boolean;
  /** Whether the client could not load the channel. */
  unreadable?: boolean;
  children?: ReactNode;
}

/** Frame is what every kind of content shares: the label, the badges, and the box. */
export const Frame = ({
  look,
  width,
  minWidth,
  names,
  units,
  strokeColor,
  fillColor,
  strip,
  contentRef,
  children,
  stale,
  missing,
  unmatched = false,
  unreadable = false,
  ...rest
}: FrameProps): ReactElement => {
  const {
    nodeKey,
    onConfigChange,
    config: { channel, inlineSize, orientation },
    deleted = false,
  } = rest;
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
    <Shell.Shell
      {...rest}
      grid={{ allowRotate: false, ...resize }}
      stale={stale ? [channel] : []}
      // A deleted channel has its own badge.
      missing={missing && !deleted ? [channel] : []}
      unmatched={unmatched && !deleted ? [channel] : []}
      unreadable={unreadable && !deleted ? [channel] : []}
    >
      <Primitive.Readout
        look={look}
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
    </Shell.Shell>
  );
};
