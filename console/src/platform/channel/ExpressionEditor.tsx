// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import type { Input } from "@synnaxlabs/lyra/input";
import { Arc, Code } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useRef } from "react";

import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";

const EXTRA_MENU_ITEMS = <ContextMenu.ReloadConsoleItem />;

export interface ExpressionEditorProps
  extends
    Input.Control<string>,
    Pick<Code.EditorProps, "autoFocus" | "plain" | "resource"> {
  /** True when the form edits a calculation that the Core stores. */
  stored?: boolean;
}

/** Edits the expression of a calculation in a form. */
export const ExpressionEditor = ({
  value,
  onChange,
  stored = false,
  ...rest
}: ExpressionEditorProps): ReactElement => {
  const editor = useRef<Code.EditorHandle>(null);
  // The editor reads its value only on mount, so it takes each value the form sets,
  // such as the stored expression after a rename of a channel that it reads.
  useEffect(() => {
    editor.current?.setValue(value);
  }, [value]);
  return (
    <Flex.Box grow className={CSS.B("calculated", "editor")}>
      <Code.Editor
        ref={editor}
        className={CSS.BE("calculated-editor", "code")}
        initialValue={value}
        language={Arc.NAME}
        // The Core edits the stored expression on a channel rename, and the form brings
        // that text here, so the language server must not edit it too.
        stored={stored}
        onValueChange={onChange}
        extraMenuItems={EXTRA_MENU_ITEMS}
        isBlock
        bordered
        rounded
        {...rest}
      />
    </Flex.Box>
  );
};
