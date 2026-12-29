// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { ReactElement } from "react";

import { createHaulItem } from "@/channel/types";

/** The text of the button that {@link DragSource} renders. */
export const DRAG_HANDLE = "Drag channel";

/** A button that drags the channel with the key. */
export const DragSource = ({
  channelKey,
}: {
  channelKey: channel.Key;
}): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <button
      onDragStart={(event) =>
        startDrag({ event, items: [createHaulItem(channelKey)], preview: null })
      }
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};
