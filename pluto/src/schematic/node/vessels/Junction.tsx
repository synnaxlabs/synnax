// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/Junction.css";

import type { schematic } from "@synnaxlabs/client";
import { box, xy } from "@synnaxlabs/x";
import { useNodeId } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Lines } from "@/schematic/edge/common/lines";
import { Route } from "@/schematic/edge/common/route";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { BUILTINS, TEE_BODIES } from "@/schematic/node/vessels/symbols";

/** JUNCTIONS are the built-in symbols where lines meet at the center. */
export const JUNCTIONS: ReadonlySet<string> = new Set(Object.keys(BUILTINS));

/** JUNCTION_SIZE is the width and height of a junction's box at scale 1. A junction
 * placed half of it up and left of a point centers on the point. */
export const JUNCTION_SIZE = 32;

const SIZE = CSS.variable("junction-size");

export interface JunctionProps {
  config: schematic.SymbolNodeConfig;
}

/**
 * Junction draws the handles of a junction with no label or controls. Lines meet at its
 * center, where the diagram draws its grip.
 */
export const Junction = ({
  config: { spec, orientation, scale },
}: JunctionProps): ReactElement | null => {
  const loose = Handle.useHeld(useNodeId()).size === 0;
  const drawing =
    spec.type === "builtin" ? BUILTINS[spec.name as keyof typeof BUILTINS] : undefined;
  if (drawing == null) return null;
  return (
    <Primitive.Div
      className={CSS.cls(CSS.B("junction"), loose && Grid.DRAG_HANDLE_CLASS)}
      style={{ [SIZE]: `${JUNCTION_SIZE * scale}px` }}
    >
      <Handle.Boundary orientation={orientation}>
        {drawing.handles.map(({ key, orientation: side }) => (
          <Handle.Handle
            key={key}
            id={key}
            location={side}
            orientation={orientation}
            left={side === "left" ? 0 : side === "right" ? 100 : 50}
            top={side === "top" ? 0 : side === "bottom" ? 100 : 50}
          />
        ))}
      </Handle.Boundary>
    </Primitive.Div>
  );
};

/** JunctionPreview draws an open junction in the symbol list and during a drag. */
export const JunctionPreview = ({
  name,
  orientation,
  scale,
  ends,
}: Pick<schematic.SymbolNodeConfig, "orientation" | "scale" | "ends"> & {
  name: string;
}): ReactElement => {
  const { handles } = BUILTINS[name as keyof typeof BUILTINS];
  const body: Lines.Body = {
    key: name,
    box: box.construct(xy.ZERO, { width: JUNCTION_SIZE, height: JUNCTION_SIZE }),
    routing: "center",
    keepouts: [],
    arms: handles.map((h) => Handle.smart(h.orientation, orientation)),
    fitting: TEE_BODIES.get(name) ?? ends,
  };
  const lines = Lines.layout({
    bodies: new Map([[name, body]]),
    pipes: [],
    cache: Route.createCache(),
  });
  const size = JUNCTION_SIZE * scale;
  return (
    <svg viewBox={`0 0 ${JUNCTION_SIZE} ${JUNCTION_SIZE}`} width={size} height={size}>
      <Lines.Paths lines={lines} drawOf={() => "tube"} />
    </svg>
  );
};
