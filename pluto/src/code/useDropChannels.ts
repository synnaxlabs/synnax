// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Status } from "@synnaxlabs/lyra/status";
import type { RefObject } from "react";

import { Channel } from "@/channel";
import type { Monaco } from "@/code/Provider";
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

/**
 * @returns props that make an element a drop target for channels. A drop inserts the
 * names of the channels at the editor position under the pointer, as one undo step.
 */
export const useDropChannels = (
  editorRef: RefObject<Monaco.editor.IStandaloneCodeEditor | null>,
): Haul.UseDropTargetReturn => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  return Haul.useDropTarget({
    type: HAUL_TYPE,
    canDrop: Channel.canDropHaulItem,
    onDrop: ({ items, event }) => {
      const dropped = Channel.filterHaulItems(items);
      const editor = editorRef.current;
      const model = editor?.getModel();
      if (editor == null || model == null || event == null) return [];
      const position = positionAt(editor, model, event);
      handleError(async () => {
        if (client == null)
          throw new DisconnectedError("Cannot insert channels: no Core connected.");
        const keys = dropped.map((item) => item.key);
        const names = new Map(
          (await client.channels.retrieve(keys)).map((ch) => [ch.key, ch.name]),
        );
        const text = keys.flatMap((k) => names.get(k) ?? []).join(CHANNEL_SEPARATOR);
        const { lineNumber, column } = position;
        const range = {
          startLineNumber: lineNumber,
          startColumn: column,
          endLineNumber: lineNumber,
          endColumn: column,
        };
        editor.executeEdits(HAUL_TYPE, [{ range, text, forceMoveMarkers: true }]);
        editor.setPosition(
          model.getPositionAt(model.getOffsetAt(position) + text.length),
        );
        editor.focus();
      }, "Failed to insert channels");
      return dropped;
    },
  });
};
