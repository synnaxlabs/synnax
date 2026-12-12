// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { BUILTINS, SIZED } from "@/schematic/node/builtins";
import { Custom } from "@/schematic/node/common/custom";
import { Symbol } from "@/schematic/symbol";

/** The symbol that a node draws, before the node's bindings apply. */
export interface Resolved {
  spec?: schematic.symbol.Spec;
  builtin: boolean;
  missing: boolean;
  failed: boolean;
  invalid: boolean;
}

/**
 * Resolves a symbol reference to its spec, reading a custom symbol from the Core. A
 * built-in that sizes itself to its pipe draws for a pipe of outer width tube when one
 * holds it.
 */
export const useResolved = (ref: schematic.symbol.Ref, tube?: number): Resolved => {
  const custom = Symbol.useResolved(ref.type === "custom" ? ref.key : null);
  switch (ref.type) {
    case "builtin": {
      const sized = tube == null ? undefined : SIZED.get(ref.name);
      const spec = sized == null || tube == null ? BUILTINS.get(ref.name) : sized(tube);
      return {
        spec,
        builtin: true,
        missing: spec == null,
        failed: false,
        invalid: false,
      };
    }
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
