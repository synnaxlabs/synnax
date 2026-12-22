// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, video } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { streamVideo } from "@/video/aether";
import { Base, type BaseProps } from "@/video/Base";
import { useChannel, useRedo, useSingleDispatch, useUndo } from "@/video/queries";
import { useKey } from "@/video/Suspended";

const useUndoRedo = (key: video.Key): Menu.UndoRedoItemsProps => {
  const { undo, canUndo } = useUndo({ key });
  const { redo, canRedo } = useRedo({ key });
  return { undo, redo, canUndo, canRedo };
};

export interface VideoProps extends Omit<BaseProps, "telem"> {
  /** Whether a dropped channel becomes the channel of the view. */
  editable?: boolean;
}

/**
 * Shows the live video of the channel of a stored video view. Render it within a
 * `Video.Suspended`.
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
  const result = Channel.useResult(channel == null ? null : { key: channel });
  const dropProps = Haul.useDropTarget({
    type: "channel_video",
    canDrop: ({ items }) => {
      const dropped = Channel.filterHaulItems(items);
      return editable && dropped.length === 1 && dropped[0].key !== channel;
    },
    onDrop: ({ items }) => {
      const [dropped] = Channel.filterHaulItems(items);
      if (dropped == null) return [];
      dispatch(video.set({ path: ["channel"], value: dropped.key }));
      return [dropped];
    },
  });

  let message: string | undefined;
  if (Channel.isDeleted(result)) message = Channel.DELETED_TEXT;
  else if (result.variant === "success" && result.data != null)
    if (!result.data.dataType.equals(DataType.VIDEO))
      message = `${result.data.name} holds no video`;
  const notice = message != null && (
    <Status.Summary center level="h3" variant="disabled" hideIcon message={message} />
  );
  return (
    <Base
      {...dropProps}
      telem={channel == null || message != null ? undefined : streamVideo({ channel })}
      undoRedo={undoRedo}
      emptyContent={notice || (channel == null ? emptyContent : undefined)}
      {...rest}
    />
  );
};
