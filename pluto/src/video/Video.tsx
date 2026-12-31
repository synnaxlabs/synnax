// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel as clientChannel,
  DataType,
  query,
  type ranger,
  video,
} from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import type { TimeRange } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/channel";
import { Flux } from "@/flux";
import { Ranger } from "@/ranger";
import { Synnax } from "@/synnax";
import { playVideo, streamVideo } from "@/video/aether";
import { Base, type BaseProps } from "@/video/Base";
import {
  useChannel,
  useRange,
  useRedo,
  useSingleDispatch,
  useUndo,
} from "@/video/queries";
import { useKey } from "@/video/Suspended";

const useUndoRedo = (key: video.Key): Menu.UndoRedoItemsProps => {
  const { undo, canUndo } = useUndo({ key });
  const { redo, canRedo } = useRedo({ key });
  return { undo, redo, canUndo, canRedo };
};

/**
 * @returns the time range that a range had when the view opened at it, so a later edit
 * of the range does not move the view away from what its user watches.
 */
const useOpenedTimeRange = (
  key: ranger.Key | undefined,
  timeRange: TimeRange | undefined,
): TimeRange | undefined => {
  const [opened, setOpened] = useState({ key, timeRange });
  if (opened.key !== key || (opened.timeRange == null && timeRange != null))
    setOpened({ key, timeRange });
  return opened.key === key ? opened.timeRange : undefined;
};

export interface VideoProps extends Omit<BaseProps, "telem" | "range"> {
  /** Whether a dropped channel becomes the channel of the view. */
  editable?: boolean;
}

/**
 * Shows the live and the recorded video of the channel of a stored video view, from the
 * start of its range if it has one. Render it within a `Video.Suspended`.
 */
export const Video = ({
  editable = true,
  emptyContent,
  ...rest
}: VideoProps): ReactElement => {
  const key = useKey();
  const channel = useChannel();
  const undoRedo = useUndoRedo(key);
  const dispatch = useSingleDispatch();
  const client = Synnax.use();
  const result = Channel.useResult(channel == null ? null : { key: channel });
  const range = useRange();
  const rangeResult = Ranger.useResult(range == null ? null : { key: range });
  const dropProps = Haul.useDropTarget({
    type: "channel_video",
    canDrop: ({ items }) => {
      const dropped = Channel.filterHaulItems(items);
      if (!editable || dropped.length !== 1 || dropped[0].key === channel) return false;
      // A drop cannot wait for a fetch, so a channel that is not in the cache passes.
      const cached = client?.channels.watch(dropped[0].key).getCached();
      return !query.isLive(cached) || cached.dataType.equals(DataType.VIDEO);
    },
    onDrop: ({ items }) => {
      const [dropped] = Channel.filterHaulItems(items);
      if (dropped == null) return [];
      dispatch(video.set({ path: ["channel"], value: dropped.key }));
      return [dropped];
    },
  });

  const missingRange = Ranger.missingText(rangeResult);
  // A range that the Core restores opens the view again.
  const timeRange = useOpenedTimeRange(
    missingRange == null ? range : undefined,
    rangeResult.data?.timeRange,
  );
  let message: string | undefined;
  if (channel == null) message = "No channel";
  else if (Flux.isDeleted(result)) message = Channel.DELETED_TEXT;
  else if (
    result.variant === "success" &&
    result.data != null &&
    !result.data.dataType.equals(DataType.VIDEO)
  )
    message = `${clientChannel.displayName(result.data)} holds no video`;
  else if (missingRange != null) message = missingRange;
  // The Core refuses a read of a channel that stores nothing.
  else if (range != null && result.data?.virtual === true) message = "Not recorded";
  const notice =
    message == null ? undefined : (
      <Status.Summary center level="h3" variant="disabled" hideIcon message={message} />
    );
  // A stream of a channel that holds no video fails, so it waits for the data type. A
  // view of a range never shows live video in its place.
  const waits =
    message != null ||
    result.variant === "loading" ||
    (range != null && timeRange == null);
  const telem =
    channel == null || waits
      ? undefined
      : {
          live: streamVideo({ channel }),
          player: playVideo({ channel, start: timeRange?.start }),
        };
  return (
    <Base
      {...dropProps}
      telem={telem}
      range={timeRange}
      undoRedo={undoRedo}
      emptyContent={channel == null ? (emptyContent ?? notice) : notice}
      {...rest}
    />
  );
};
