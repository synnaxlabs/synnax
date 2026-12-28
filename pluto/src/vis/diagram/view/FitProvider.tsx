// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { Viewport } from "@xyflow/react";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  useRef,
} from "react";

/** The view that a fit made, and the size of the diagram that it fits. */
export interface Fitted extends Viewport {
  width: number;
  height: number;
}

const [FittedContext, useFittedContext] =
  context.create<RefObject<Fitted | null> | null>({
    defaultValue: null,
    displayName: "Diagram.View.Fitted",
  });

export { useFittedContext };

/** Shares the view that the last whole fit made between the hooks of one diagram. */
export const FitProvider = ({ children }: PropsWithChildren): ReactElement => {
  const fittedRef = useRef<Fitted | null>(null);
  return <FittedContext value={fittedRef}>{children}</FittedContext>;
};
