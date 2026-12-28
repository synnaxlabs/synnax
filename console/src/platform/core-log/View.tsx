// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/core-log/View.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { type ReactElement, useEffect, useLayoutEffect, useRef, useState } from "react";

import type { Entry } from "@/platform/core-log/entry";
import { CSS } from "@/platform/css";

// How near its end a scrolled log still follows new lines, for fractional pixels.
const END_SLACK_PX = 8;

const LEVEL_MODIFIERS: Record<string, string> = {
  debug: "debug",
  warn: "warn",
  error: "error",
  dpanic: "error",
  panic: "error",
  fatal: "error",
};

interface LineProps extends Entry {
  showDate: boolean;
}

const Line = ({ level, time, logger, text, showDate }: LineProps): ReactElement => {
  const modifier = level == null ? undefined : LEVEL_MODIFIERS[level];
  return (
    <span
      className={CSS.cls(
        CSS.BE("core-log", "line"),
        modifier != null && CSS.BEM("core-log", "line", modifier),
      )}
    >
      {time != null && (
        <span className={CSS.BE("core-log", "time")}>
          {time.toString(showDate ? "dateTime" : "time", "local")}{" "}
        </span>
      )}
      {level != null && (
        <span className={CSS.BE("core-log", "level")}>{level.toUpperCase()} </span>
      )}
      {logger !== "" && <span className={CSS.BE("core-log", "logger")}>{logger} </span>}
      {text}
    </span>
  );
};

const isAtEnd = (el: HTMLElement): boolean =>
  el.scrollHeight - el.scrollTop - el.clientHeight <= END_SLACK_PX;

const holdsSelection = (el: HTMLElement): boolean => {
  const selection = getSelection();
  if (selection == null || selection.isCollapsed) return false;
  return selection.getRangeAt(0).intersectsNode(el);
};

export interface ViewProps {
  entries: Entry[];
  /** Whether each line shows its date, for a log of more than one day. */
  showDate?: boolean;
  className?: string;
}

/**
 * Shows the log of a Core or a Driver. It follows new lines while the view sits at the
 * end of the log. A scroll up or a text selection holds the lines still until the
 * person comes back to the end.
 */
export const View = ({
  entries,
  showDate = false,
  className,
}: ViewProps): ReactElement => {
  const ref = useRef<HTMLPreElement>(null);
  const [held, setHeld] = useState<Entry[] | null>(null);
  const shown = held ?? entries;
  // A hold keeps the lines on screen, which can be newer than a handler's closure.
  const shownRef = useRef(shown);
  useLayoutEffect(() => {
    shownRef.current = shown;
    const el = ref.current;
    if (held == null && el != null) el.scrollTop = el.scrollHeight;
  }, [shown, held]);
  const hold = (): void => setHeld((prev) => prev ?? shownRef.current);
  useEffect(() => {
    const handleSelectionChange = (): void => {
      const el = ref.current;
      if (el == null) return;
      if (holdsSelection(el)) hold();
      else if (isAtEnd(el)) setHeld(null);
    };
    document.addEventListener("selectionchange", handleSelectionChange);
    return () => document.removeEventListener("selectionchange", handleSelectionChange);
  }, []);
  const handleScroll = (): void => {
    const el = ref.current;
    if (el == null) return;
    if (isAtEnd(el) && !holdsSelection(el)) setHeld(null);
    else hold();
  };
  return (
    <div className={CSS.cls(CSS.B("core-log"), className)}>
      <pre
        ref={ref}
        className={CSS.BE("core-log", "lines")}
        aria-label="Log"
        onScroll={handleScroll}
      >
        {shown.map((entry, i) => (
          <Line key={i} showDate={showDate} {...entry} />
        ))}
      </pre>
      {held != null && (
        <Button.Button
          className={CSS.BE("core-log", "latest")}
          variant="filled"
          size="small"
          onClick={() => {
            getSelection()?.removeAllRanges();
            setHeld(null);
          }}
        >
          <Icon.Arrow.Down />
          Jump to latest
        </Button.Button>
      )}
    </div>
  );
};
