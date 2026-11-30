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
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { BUILT_INS } from "@/schematic/node/vessels/symbols";

/** JUNCTIONS are the built-in symbols where lines meet at the center. */
export const JUNCTIONS: ReadonlySet<string> = new Set(Object.keys(BUILT_INS));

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
  const drawing =
    spec.type === "builtin"
      ? BUILT_INS[spec.name as keyof typeof BUILT_INS]
      : undefined;
  if (drawing == null) return null;
  return (
    <Primitive.Div className={CSS.B("junction")}>
      <Custom.Drawing spec={drawing} builtIn orientation={orientation} scale={scale} />
    </Primitive.Div>
  );
};
