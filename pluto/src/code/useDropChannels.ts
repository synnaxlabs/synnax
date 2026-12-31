// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DisconnectedError,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Status } from "@synnaxlabs/lyra/status";
import type { RefObject } from "react";

import { Channel } from "@/channel";
import { type Monaco, useMonaco } from "@/code/Provider";
import { Synnax } from "@/synnax";

const HAUL_TYPE = "code-editor";

// Arc separates the items of every list, such as call arguments and routing tables,
// with a comma. Names that only a space separates parse as nothing.
const CHANNEL_SEPARATOR = ", ";

const positionAt = (
  editor: Monaco.editor.ICodeEditor,
  model: Monaco.editor.ITextModel,
  { clientX, clientY }: { clientX: number; clientY: number },
): Monaco.IPosition =>
  editor.getTargetAtClientPoint(clientX, clientY)?.position ??
  model.getPositionAt(model.getValueLength());

const collapsedRange = ({ lineNumber, column }: Monaco.IPosition): Monaco.IRange => ({
  startLineNumber: lineNumber,
  startColumn: column,
  endLineNumber: lineNumber,
  endColumn: column,
});

// Inserts the handles of the channels at the point, which moves with the edits that
// land while the handles load.
const insertHandles = async (
  client: Client | null,
  keys: channel.Key[],
  editor: Monaco.editor.ICodeEditor,
  model: Monaco.editor.ITextModel,
  point: Monaco.editor.IEditorDecorationsCollection,
): Promise<void> => {
  try {
    if (client == null)
      throw new DisconnectedError("Cannot insert channels: no Core connected.");
    const channels = await client.channels.lookUp(keys);
    const range = model.isDisposed() ? null : point.getRange(0);
    if (range == null) return;
    const text = channels.map((ch) => ch.handle).join(CHANNEL_SEPARATOR);
    const start = range.getStartPosition();
    editor.pushUndoStop();
    editor.executeEdits(HAUL_TYPE, [
      { range: collapsedRange(start), text, forceMoveMarkers: true },
    ]);
    editor.pushUndoStop();
    editor.setPosition(model.getPositionAt(model.getOffsetAt(start) + text.length));
    editor.focus();
  } finally {
    point.clear();
  }
};

/**
 * @returns props that make an element a drop target for channels. A drop inserts the
 * handles of the channels at the editor position under the pointer, as one undo step.
 * It copies the channels, so the drag source keeps them.
 */
export const useDropChannels = (
  editorRef: RefObject<Monaco.editor.IStandaloneCodeEditor | null>,
): Haul.UseDropTargetReturn => {
  const client = Synnax.use();
  const monaco = useMonaco();
  const handleError = Status.useErrorHandler();
  return Haul.useDropTarget({
    type: HAUL_TYPE,
    canDrop: Channel.canDropHaulItem,
    onDrop: ({ items, event }) => {
      const editor = editorRef.current;
      const model = editor?.getModel();
      if (editor == null || model == null || event == null) return [];
      const keys = Channel.filterHaulItems(items).map((item) => item.key);
      const point = editor.createDecorationsCollection([
        {
          range: collapsedRange(positionAt(editor, model, event)),
          options: {
            stickiness:
              monaco.editor.TrackedRangeStickiness.NeverGrowsWhenTypingAtEdges,
          },
        },
      ]);
      handleError(
        async () => await insertHandles(client, keys, editor, model, point),
        "Failed to insert channels",
      );
      return [];
    },
  });
};
