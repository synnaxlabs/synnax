// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/Thumbnail.css";

import type { ReactElement } from "react";

import { CSS } from "@/css";
import { type Config, resolveSpec, type Variant } from "@/schematic/node/registry";

// The toolbar previews of these symbols contain text or controls at full size.
const FIELD = "M3 4H17Q19 4 19 6V14Q19 16 17 16H3Q1 16 1 14V6Q1 4 3 4Z";
const OUTLINES: Partial<Record<Variant, string>> = {
  button: "M7 4H13A6 6 0 0 1 13 16H7A6 6 0 0 1 7 4Z",
  gauge: "M2.6 15.2A8.5 8.5 0 1 1 17.4 15.2M13.4 6.7L15.2 4.3M7.5 11H12.5",
  input: `${FIELD}M6 7V13`,
  off_page_reference: "M1 4H13L19 10L13 16H1Z",
  readout: `${FIELD}M13 4V16`,
  select: `${FIELD}M7 9L10 12L13 9`,
  setpoint: `${FIELD}M5 10H15M12 7L15 10L12 13`,
  text_box: "M2 5H18M2 10H18M2 15H12",
};

export interface ThumbnailProps {
  config: Config;
  className?: string;
}

/**
 * Thumbnail draws a small, plain preview of a symbol: gray, with thin strokes and no
 * text, in a 2.5rem square.
 */
export const Thumbnail = ({ config, className }: ThumbnailProps): ReactElement => {
  const { Preview } = resolveSpec(config.variant);
  const outline = OUTLINES[config.variant];
  return (
    <div className={CSS.cls(CSS.B("symbol-thumbnail"), className)}>
      {outline == null ? (
        <Preview {...config} scale={0.5} />
      ) : (
        <svg
          viewBox="0 0 20 20"
          aria-hidden
          className={CSS.BE("symbol-thumbnail", "outline")}
        >
          <path d={outline} />
        </svg>
      )}
    </div>
  );
};
