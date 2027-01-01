// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import type { Input } from "@synnaxlabs/lyra/input";
import { Arc, Code } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useRef } from "react";

import { useCalculatedFormContext } from "@/platform/channel/CalculatedForm";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";

const EXTRA_MENU_ITEMS = <ContextMenu.ReloadConsoleItem />;

/**
 * @returns the channels that the expression reads, as bare names or as paths. The
 * language server marks each name of a path such as `stand.pt_01` as its own token.
 */
const readsOf = (tokens: Code.SemanticToken[], text: string): string[] => {
  const reads: string[] = [];
  let end = -1;
  for (const { type, text: name, offset } of tokens) {
    if (type !== "channel") continue;
    if (reads.length > 0 && text.slice(end, offset).trim() === ".")
      reads[reads.length - 1] += `.${name}`;
    else reads.push(name);
    end = offset + name.length;
  }
  return [...new Set(reads)];
};

export interface ExpressionEditorProps
  extends Input.Control<string>, Pick<Code.EditorProps, "autoFocus" | "plain"> {}

/** Edits the expression of a calculation in a CalculatedForm. */
export const ExpressionEditor = ({
  value,
  onChange,
  ...rest
}: ExpressionEditorProps): ReactElement => {
  const { resource, setReads } = useCalculatedFormContext("Channel.ExpressionEditor");
  const editor = useRef<Code.EditorHandle>(null);
  // The editor reads its value only on mount, so it takes each value the form sets,
  // such as the stored expression after a rename of a channel that it reads.
  useEffect(() => {
    editor.current?.setValue(value);
  }, [value]);
  return (
    <Flex.Box grow className={CSS.B("calculated", "editor")}>
      <Code.Editor
        // The editor reads its resource only on mount.
        key={resource?.key}
        ref={editor}
        className={CSS.BE("calculated-editor", "code")}
        initialValue={value}
        language={Arc.NAME}
        // The Core edits the stored expression on a channel rename, and the form brings
        // that text here, so the language server must not edit it too.
        stored={resource?.type === channel.TYPE_RESOURCE_ID.type}
        onValueChange={onChange}
        onSemanticTokensChange={(tokens, text) => setReads(readsOf(tokens, text))}
        extraMenuItems={EXTRA_MENU_ITEMS}
        isBlock
        resource={resource}
        bordered
        rounded
        {...rest}
      />
    </Flex.Box>
  );
};
