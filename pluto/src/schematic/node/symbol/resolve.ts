// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { BUILTINS, flangeFaced, FRAMED, PARTS } from "@/schematic/node/builtins";
import { Custom } from "@/schematic/node/common/custom";
import { Region } from "@/schematic/node/common/region";
import { Exchangers } from "@/schematic/node/exchangers";
import { Sensors } from "@/schematic/node/sensors";
import { Symbol } from "@/schematic/symbol";

/** The symbol that a node draws, before the node's bindings apply. */
export interface Resolved {
  spec?: schematic.symbol.Spec;
  /** frame is the box the symbol keeps when its spec draws at another size than its
   * box: for its pipe, or larger than the box it had before, as the thruster does. */
  frame?: Custom.Frame;
  builtin: boolean;
  openPorts?: boolean;
  missing: boolean;
  failed: boolean;
  invalid: boolean;
}

/** Resolves the drawing and frame at a scale, including a proposed resize. */
export const resolveBuiltin = (
  name: string,
  tubes?: Custom.Tubes,
  scale?: number,
  config?: schematic.SymbolNodeConfig,
): Resolved => {
  const framed = FRAMED.get(name);
  const base = BUILTINS.get(name);
  const tube = Custom.widest(tubes);
  const sized = PARTS.get(name);
  let spec = base;
  let frame: Custom.Frame | undefined;
  if (framed != null) {
    spec = framed.draw(tubes, scale, config);
    frame = framed.frame;
  } else if (config != null && name === "immersion_coil")
    spec = Exchangers.coil(config, tubes, scale);
  else if (config?.mountingHeight != null && Sensors.isMountable(name))
    spec = Sensors.drawMounted(name, config, tube, scale);
  else if (config?.probeDepth != null && Sensors.isProbe(name))
    spec = Sensors.drawProbe(name, config, tube, scale);
  else if (sized != null && tube != null) spec = sized(tube, scale, tubes);
  if (frame == null && spec !== base && base != null) {
    const dimensions = Region.measure(base.drawing.markup);
    if (dimensions != null) frame = { dimensions };
  }
  return {
    spec,
    ...(frame == null ? {} : { frame }),
    builtin: true,
    openPorts: (framed != null || sized != null) && !flangeFaced(name),
    missing: spec == null,
    failed: false,
    invalid: false,
  };
};

/**
 * Resolves a symbol reference to its spec, reading a custom symbol from the Core.
 * tubes holds the outer width of the pipe on each handle. A line part draws for the
 * widest of them, and a valve or a pump draws for them at the scale of its node.
 */
export const useResolved = (
  ref: schematic.symbol.Ref,
  tubes?: Custom.Tubes,
  scale?: number,
  config?: schematic.SymbolNodeConfig,
): Resolved => {
  const custom = Symbol.useResolved(ref.type === "custom" ? ref.key : null);
  switch (ref.type) {
    case "builtin":
      return resolveBuiltin(ref.name, tubes, scale, config);
    case "custom": {
      const spec = custom.symbol?.data;
      // The check parses the markup, so it runs here, where it is cached on the spec.
      const invalid = spec != null && !Custom.isValidSVG(spec.drawing.markup);
      const { missing, failed } = custom;
      return { spec, builtin: false, missing, failed, invalid };
    }
    case "missing":
      return { builtin: false, missing: true, failed: false, invalid: false };
  }
};
