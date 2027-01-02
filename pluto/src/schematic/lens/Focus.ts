// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useFocus } from "@/schematic/lens/Provider";
import { Control } from "@/telem/control";
import { Problem } from "@/vis/problem";

/**
 * Focus keeps only the parts of the line under the pointer bright, over the lens. The
 * line is one of the control legend, or of the list of problems.
 */
export const Focus = (): null => {
  const held = Control.Parts.useRead((s) => s.getFocus()) ?? null;
  const lost = Problem.useFocused();
  useFocus(lost ?? held, { fadesLost: lost != null });
  return null;
};
