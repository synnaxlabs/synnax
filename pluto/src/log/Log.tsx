// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { streamMultiChannelLog } from "@/log/aether";
import { Base, type BaseProps } from "@/log/Base";
import { filterNewChannels } from "@/log/channels";
import { use, useRedo, useSingleDispatch, useUndo } from "@/log/queries";
import { useKey } from "@/log/Suspended";

const useUndoRedo = (
  key: log.Key,
  enabled?: Triggers.Condition,
): Menu.UndoRedoItemsProps => {
  const { undo, canUndo } = useUndo({ key });
  const { redo, canRedo } = useRedo({ key });
  Triggers.useUndoRedo({ undo, redo, enabled });
  return { undo, redo, canUndo, canRedo };
};

export interface LogProps extends Omit<
  BaseProps,
  | "channels"
  | "telem"
  | "channelNamesHidden"
  | "timestampsHidden"
  | "timestampPrecision"
  | "timeZone"
> {
  /** Whether dropped channels join the log. */
  editable?: boolean;
}

// Log is the connected log visualization. It reads the full log document from the
// Pluto flux store keyed by the surrounding Log scope, builds the streaming telemetry
// source internally, and renders the Base primitive. Cmd+Z / Cmd+Shift+Z are wired to
// undo and redo, gated by enableTriggers. The component suspends until the record is in
// cache, so callers must render it within a Log.Suspended boundary.
export const Log = ({
  enableTriggers,
  editable = true,
  ...rest
}: LogProps): ReactElement | null => {
  const key = useKey();
  const {
    channels,
    channelNamesHidden,
    timestampsHidden,
    timestampPrecision,
    timeZone,
  } = use({ key });
  const undoRedo = useUndoRedo(key, enableTriggers);
  const telem = streamMultiChannelLog({ channels: [] });
  const dispatch = useSingleDispatch();
  const additionsOf = (items: Haul.Item[]): Channel.HaulItem[] => {
    const dropped = Channel.filterHaulItems(items);
    const added = filterNewChannels(
      channels.map((e) => e.channel),
      dropped.map(({ key }) => key),
    );
    return added.flatMap((key) => dropped.find((item) => item.key === key) ?? []);
  };
  const dropProps = Haul.useDropTarget({
    type: "channel_log",
    canDrop: ({ items }) => editable && additionsOf(items).length > 0,
    onDrop: ({ items }) => {
      const additions = additionsOf(items);
      if (additions.length > 0)
        dispatch(additions.map(({ key }) => log.addChannel({ channel: key })));
      return additions;
    },
  });
  return (
    <Base
      {...dropProps}
      telem={telem}
      channels={channels}
      channelNamesHidden={channelNamesHidden}
      timestampsHidden={timestampsHidden}
      timestampPrecision={timestampPrecision}
      timeZone={timeZone}
      enableTriggers={enableTriggers}
      undoRedo={undoRedo}
      {...rest}
    />
  );
};
