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
import { type Config, resolveSpec } from "@/schematic/node/registry";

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
  return (
    <div className={CSS.cls(CSS.B("symbol-thumbnail"), className)}>
      <Preview {...config} scale={0.5} />
    </div>
  );
};
