// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/code/Preview.css";

import { useResize } from "@synnaxlabs/lyra/hooks";
import { Text } from "@synnaxlabs/lyra/text";
import { Code } from "@synnaxlabs/pluto";
import { scheduler } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";
import { flushSync } from "react-dom";

import { CSS } from "@/platform/css";

export interface PreviewProps {
  code: string;
  /** The language that colors the code, as an editor of the language colors it. */
  language: string;
  /** The most lines shown. */
  lines?: number;
}

/**
 * Shows code in a box, colored as in its editor. It shows plain text until colored. A
 * preview cut by its line limit or by the height of its box shows how many lines the
 * code has.
 */
export const Preview = ({
  code,
  language,
  lines,
}: PreviewProps): ReactElement | null => {
  const [overflows, setOverflows] = useState(false);
  // The count takes room from the code. A resize inside a resize callback loops the
  // observer, so the count renders in the next frame, before the browser reports sizes.
  const [measure] = useState(() =>
    scheduler.throttleToFrame((el: HTMLElement) =>
      flushSync(() => setOverflows(el.scrollHeight > el.clientHeight)),
    ),
  );
  useEffect(() => measure.cancel, [measure]);
  const ref = useResize<HTMLPreElement>((_, el) => measure(el), { triggers: ["y"] });
  const all = code.trimEnd().split("\n");
  const shown = lines == null ? all : all.slice(0, lines);
  const cut = overflows || all.length > shown.length;
  const text = shown.join("\n");
  const html = Code.useColorized(text, language);
  if (text === "") return null;
  return (
    <div
      className={CSS.cls(CSS.B("code-preview"), cut && CSS.BM("code-preview", "cut"))}
    >
      {html == null ? (
        <pre ref={ref}>{text}</pre>
      ) : (
        <pre ref={ref} dangerouslySetInnerHTML={{ __html: html }} />
      )}
      {cut && (
        <Text.Text className={CSS.BE("code-preview", "count")} level="small" color={9}>
          {all.length} lines
        </Text.Text>
      )}
    </div>
  );
};
