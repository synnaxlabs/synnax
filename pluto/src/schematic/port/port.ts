// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

/** Pipe is what free reads of a pipe: its key and the handles it joins. */
export type Pipe = Pick<schematic.Edge, "key" | "source" | "target">;

/**
 * free returns true when a pipe from the symbol source may end on handle. A pipe never
 * joins a symbol to itself, and a handle holds one pipe. The handles of moving, a pipe
 * whose end a person drags, count as free.
 */
export const free = (
  pipes: Pipe[],
  source: string,
  handle: schematic.Handle,
  moving?: string,
): boolean =>
  handle.node !== source &&
  !pipes.some(
    (p) =>
      p.key !== moving &&
      [p.source, p.target].some(
        (h) => h.node === handle.node && h.param === handle.param,
      ),
  );
