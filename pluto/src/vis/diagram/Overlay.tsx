// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactPortal } from "react";
import { createPortal } from "react-dom";

import { CSS } from "@/css";
import { useContext } from "@/vis/diagram/Context";

/**
 * A layer for panels and controls over the diagram and the text of its nodes, and under
 * a legend. React Flow keeps its other children under the canvas that draws the text.
 * Give each child its own position. The gaps between the children pass presses to the
 * diagram.
 */
export const Overlay = ({ children }: PropsWithChildren): ReactPortal | null => {
  const { container } = useContext();
  if (container == null) return null;
  return createPortal(
    <div className={CSS.BE("diagram", "overlay")}>{children}</div>,
    container,
  );
};
Overlay.displayName = "Diagram.Overlay";
