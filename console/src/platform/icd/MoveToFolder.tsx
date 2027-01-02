// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { type deep, unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Task } from "@/platform/task";

/** Channels of a task, and how to rename the new ones among them. */
export type Move = Task.MoveChannelsProps;

/**
 * @returns the move of the channels that bindings at path hold: that of field, or of
 * each field when it is undefined.
 */
export const moveOf = <B extends icd.ReadBinding | icd.WriteBinding>(
  ctx: Form.ContextValue,
  path: deep.Path<B[]>,
  field?: icd.FieldKey,
): Move => {
  const isMoved = (b: B): boolean => field == null || b.field === field;
  return {
    channels: ctx
      .get(path)
      .value.flatMap((b) => (isMoved(b) && "channel" in b ? [b.channel] : [])),
    onRename: (inFolder) =>
      ctx.set(
        path,
        ctx
          .get(path)
          .value.map((b) =>
            isMoved(b) && "channel" in b && b.channel === 0
              ? { ...b, name: inFolder(b.name) }
              : b,
          ),
      ),
  };
};

export interface MoveToFolderProps {
  moves: Move[];
}

/** The Move to folder item of a tree. It moves nothing, and so hides, on no channel. */
export const MoveToFolder = ({ moves }: MoveToFolderProps): ReactElement | null => {
  const { batch } = Form.useContext();
  const channels = unique.unique(moves.flatMap((move) => move.channels));
  if (channels.length === 0) return null;
  return (
    <Task.MoveChannels
      channels={channels}
      onRename={(inFolder) =>
        batch(() => moves.forEach(({ onRename }) => onRename(inFolder)))
      }
    />
  );
};
