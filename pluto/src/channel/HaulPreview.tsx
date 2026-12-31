// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { ReactElement, ReactNode } from "react";

import { resolveIcon } from "@/channel/resolveIcon";
import { resolveKindName } from "@/channel/resolveKindName";
import { Telem } from "@/telem";

export interface HaulPreviewProps {
  channel: channel.Payload;
  /** How many items the drag carries. */
  count?: number;
}

/** The drag preview of a channel: its name, data type, and kind. */
export const HaulPreview = ({ channel: ch, count }: HaulPreviewProps): ReactElement => {
  const Icon = resolveIcon(ch);
  const kind = resolveKindName(ch);
  const facts: ReactNode[] = [Telem.resolveDataTypeName(ch.dataType)];
  if (kind != null) facts.push(kind);
  return (
    <Haul.Preview
      icon={<Icon />}
      name={channel.displayName(ch)}
      facts={facts}
      count={count}
    />
  );
};
