// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/mosaic/Mosaic.css";

import { Haul } from "@synnaxlabs/lyra/haul";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { useContext } from "@/mosaic/Frame";
import { filterTabCreateHaulItems, filterTabDropHaulItems } from "@/mosaic/haul";

/**
 * Shield covers a leaf's content while a tab or OS file drag is in flight so drag
 * events reach the leaf instead of being swallowed by embedded content (canvases,
 * iframes). A yielding tab-create item leaves the content uncovered. Render it inside
 * the leaf's content region — a positioned container that does NOT include the tab
 * strip. Covering a dragged tab mid-dragstart cancels the native drag, so the shield
 * must never overlap the strip.
 */
export const Shield = (): ReactElement | null => {
  const { onFileDrop } = useContext("Mosaic.Shield");
  const items = Haul.useDraggingState().items;
  const acceptsFiles = onFileDrop != null;
  const active =
    filterTabDropHaulItems(items).length > 0 ||
    filterTabCreateHaulItems(items).some(({ data }) => data?.yielding !== true) ||
    (acceptsFiles && Haul.filterByType(Haul.FILE_TYPE, items).length > 0);
  if (!active) return null;
  return <div className={CSS.BE("mosaic", "shield")} />;
};
