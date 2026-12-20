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

import { useContext } from "@/vis/diagram/Context";

/**
 * Draws its children over the diagram and the text of its nodes. React Flow keeps its
 * children in a layer of their own, under the canvas that draws the text. Place each
 * child with its own position and z-index.
 */
export const Overlay = ({ children }: PropsWithChildren): ReactPortal | null => {
  const { container } = useContext();
  return container == null ? null : createPortal(children, container);
};
Overlay.displayName = "Diagram.Overlay";
