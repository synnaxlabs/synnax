// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { log } from "@synnaxlabs/client";
import type { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { streamMultiChannelLog } from "@/log/aether";
import { Base, type BaseProps } from "@/log/Base";
import { use, useRedo, useUndo } from "@/log/queries";
import { useKey } from "@/log/Suspended";

const useUndoRedo = (key: log.Key): Menu.UndoRedoItemsProps => {
  const { undo, canUndo } = useUndo({ key });
  const { redo, canRedo } = useRedo({ key });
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
> {}

// Log is the connected log visualization. It reads the full log document from the
// Pluto flux store keyed by the surrounding Log scope, builds the streaming telemetry
// source internally, and renders the Base primitive with undo and redo for the log. The
// component suspends until the record is in cache, so callers must render it within a
// Log.Suspended boundary.
export const Log = (props: LogProps): ReactElement | null => {
  const key = useKey();
  const {
    channels,
    channelNamesHidden,
    timestampsHidden,
    timestampPrecision,
    timeZone,
  } = use({ key });
  const undoRedo = useUndoRedo(key);
  const telem = streamMultiChannelLog({ channels: [] });
  return (
    <Base
      telem={telem}
      channels={channels}
      channelNamesHidden={channelNamesHidden}
      timestampsHidden={timestampsHidden}
      timestampPrecision={timestampPrecision}
      timeZone={timeZone}
      undoRedo={undoRedo}
      {...props}
    />
  );
};
