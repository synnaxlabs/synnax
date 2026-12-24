// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/log/Log.css";

import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { context } from "@synnaxlabs/lyra/context";
import type { Flex } from "@synnaxlabs/lyra/flex";
import { useCombinedRefs, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { box, strings, TimeStamp, type xy } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useEffect, useRef } from "react";

import { CSS } from "@/css";
import { type log, search } from "@/log/aether";
import { use, type UseProps } from "@/log/use";
import { Canvas } from "@/vis/canvas";

/** Selects every line of the log. */
export const SELECT_ALL_COMMAND = "log_select_all";
/** Clears the selection of the log. */
export const CLEAR_SELECTION_COMMAND = "log_clear_selection";
/** Pauses or resumes the scrolling of the log. */
export const HOLD_COMMAND = "log_toggle_hold";

// Holds whether lines streamed in that the enclosing paused log has not shown.
const [UnseenContext, useUnseen] = context.create({
  defaultValue: false,
  displayName: "Log.Unseen",
});
export { useUnseen };

// Holds the oldest time a filtered log has read back to, in the log's time zone. Empty
// when no filter runs or the reads hold every stored sample.
const [SearchedToContext, useSearchedTo] = context.create({
  defaultValue: "",
  displayName: "Log.SearchedTo",
});
export { useSearchedTo };

const toText = (lines: log.Line[]): string => lines.map((l) => l.text).join("\n");

const toTextBlob = (lines: log.Line[]): Blob =>
  new Blob([toText(lines)], { type: "text/plain" });

const toHTMLBlob = (lines: log.Line[]): Blob => {
  const body = lines.map((l) => {
    const escaped = strings.escapeHTML(l.text);
    if (l.color.length === 0) return escaped;
    // Preserve color and font when pasting into rich text editors.
    return `<span style="color: ${strings.escapeHTML(l.color)}">${escaped}</span>`;
  });
  const html = `<pre style="font-family: monospace">${body.join("\n")}</pre>`;
  return new Blob([html], { type: "text/html" });
};

export interface JumpContextValue {
  /** Pauses the log and moves its view to the next match in direction. */
  jump: (direction: log.Direction) => void;
  status: log.JumpStatus;
}

const [JumpContext, useJumpContext] = context.create<JumpContextValue>({
  displayName: "Log.JumpContext",
  providerName: "Log.Base",
});

/** Returns how to jump between the search matches of the surrounding log. */
export const useJump = (): JumpContextValue => useJumpContext("Log.useJump");

const PARTIAL_DESCRIPTION =
  "The copy holds only the lines the log keeps in memory, not every stored value.";

const EMPTY_CONTENT = (
  <Status.Summary center level="h3" variant="disabled" hideIcon>
    No log entries
  </Status.Summary>
);

export interface BaseProps extends UseProps, Omit<Flex.BoxProps, "color"> {
  emptyContent?: ReactElement;
  extraContextMenuItems?: ReactNode;
  /**
   * When set, the context menu offers undo and redo for the host document, and the
   * undo and redo keys run them.
   */
  undoRedo?: Menu.UndoRedoItemsProps;
}

export const Base = ({
  aetherKey,
  font,
  className,
  visible,
  channelNamesHidden,
  timestampsHidden,
  timestampPrecision,
  timeZone,
  channels,
  search: query,
  emptyContent = EMPTY_CONTENT,
  color,
  telem,
  extraContextMenuItems,
  undoRedo,
  hold,
  onHold,
  position,
  onLeave,
  children,
  ...rest
}: BaseProps): ReactElement | null => {
  const { state, setState, methods } = use({
    aetherKey,
    font,
    visible,
    channelNamesHidden,
    timestampsHidden,
    timestampPrecision,
    timeZone,
    channels,
    search: query,
    color,
    telem,
    hold,
    onHold,
    position,
    onLeave,
  });

  const {
    scrolling,
    empty,
    loading,
    blank,
    selectionStart,
    selectionEnd,
    selectionEmpty,
    unseen,
    searchedTo,
    jumpStatus,
  } = state;

  // A search with no pattern has no match to jump to, so the log stays as it is.
  const jump = (direction: log.Direction): void => {
    const { text = "", mode = "text" } = query ?? {};
    if (search.compile({ text, mode }) != null) methods.jump(direction);
  };

  const resizeRef = Canvas.useRegion((b) => setState((s) => ({ ...s, region: b })));
  const containerRef = useRef<HTMLDivElement>(null);
  const combinedRef = useCombinedRefs(resizeRef, containerRef);

  const stateRef = useSyncedRef(state);
  const pointerRef = useRef<xy.XY>({ x: 0, y: 0 });
  const frameRef = useRef<number | null>(null);
  const detachDragRef = useRef<(() => void) | null>(null);
  useEffect(() => () => detachDragRef.current?.(), []);

  // Past the top or bottom edge, each drag scrolls the log a step, so the drag repeats
  // once a frame while the pointer stays there.
  const sendDrag = () => {
    frameRef.current = null;
    const { y } = pointerRef.current;
    methods.drag(pointerRef.current);
    const { region } = stateRef.current;
    if (y < box.top(region) || y > box.bottom(region))
      frameRef.current = requestAnimationFrame(sendDrag);
  };

  const startDrag = () => {
    const handleMove = (e: MouseEvent) => {
      // A release outside the window sends no mouseup.
      if ((e.buttons & 1) === 0) {
        stop();
        return;
      }
      pointerRef.current = { x: e.clientX, y: e.clientY };
      if (frameRef.current == null) sendDrag();
    };
    const detach = () => {
      window.removeEventListener("mousemove", handleMove);
      window.removeEventListener("mouseup", stop);
      window.removeEventListener("blur", stop);
      if (frameRef.current != null) cancelAnimationFrame(frameRef.current);
      frameRef.current = null;
      detachDragRef.current = null;
    };
    const stop = () => {
      detach();
      methods.release();
    };
    detachDragRef.current?.();
    detachDragRef.current = detach;
    window.addEventListener("mousemove", handleMove);
    window.addEventListener("mouseup", stop);
    window.addEventListener("blur", stop);
  };

  // The worker selects on a press, and the drag moves the end of the selection.
  const handleMouseDown = (e: React.MouseEvent) => {
    if (e.button !== 0) return;
    const { clientX: x, clientY: y, shiftKey } = e;
    pointerRef.current = { x, y };
    methods.press({ x, y }, shiftKey);
    startDrag();
  };

  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  // The worker formats the lines only now, so a large selection costs nothing until a
  // copy. The write must start inside the user gesture, so the item holds promises. An
  // insecure context has no ClipboardItem, so it copies plain text once the lines
  // arrive, and a browser refuses that copy if the gesture has expired.
  const copyToClipboard = () => {
    const selection = methods.selection();
    const lines = selection.then((s) => s.lines);
    handleError(async () => {
      if (typeof ClipboardItem === "undefined")
        await clipboard.writeText(toText(await lines));
      else
        await navigator.clipboard.write([
          new ClipboardItem({
            "text/html": lines.then(toHTMLBlob),
            "text/plain": lines.then(toTextBlob),
          }),
        ]);
      const { length } = await lines;
      const message = `Copied ${strings.count(length, "line")} to clipboard`;
      if ((await selection).partial)
        addStatus({ variant: "warning", message, description: PARTIAL_DESCRIPTION });
      else addStatus({ variant: "success", message });
    }, "Failed to copy to clipboard");
  };

  const selectAll = (): void => methods.selectAll();
  const clearSelection = (): void => methods.clearSelection();

  const { className: menuClassName, ...menuProps } = Menu.useContextMenu();
  const selected = selectionStart >= 0 && selectionEnd >= 0;
  const hasSelection = selected && !selectionEmpty && !empty && !blank;

  const handleMenuSelect = (key: string) => {
    if (key === "copy") copyToClipboard();
  };

  const menuContent = () => (
    <Menu.Menu onChange={handleMenuSelect}>
      {undoRedo != null && (
        <>
          <Menu.UndoRedoItems {...undoRedo} />
          <Menu.Divider />
        </>
      )}
      <Menu.Item
        itemKey="copy"
        shortcut={Shortcut.COPY_COMMAND}
        disabled={!hasSelection}
      >
        <Icon.Copy />
        Copy
      </Menu.Item>
      {extraContextMenuItems != null && (
        <>
          <Menu.Divider />
          {extraContextMenuItems}
        </>
      )}
    </Menu.Menu>
  );

  return (
    <Menu.ContextMenu className={menuClassName} menu={menuContent} {...menuProps}>
      <div
        ref={combinedRef}
        role="log"
        tabIndex={-1}
        className={CSS.cls(CSS.B("log"), className)}
        onWheel={(e) => methods.wheel(e.deltaY)}
        onMouseDown={handleMouseDown}
        onCopy={(e) => {
          if (!hasSelection) return;
          e.preventDefault();
          copyToClipboard();
        }}
        onContextMenu={menuProps.open}
        {...rest}
      >
        <Shortcut.Handler command={SELECT_ALL_COMMAND} onRun={selectAll} />
        {selected && (
          <Shortcut.Handler command={CLEAR_SELECTION_COMMAND} onRun={clearSelection} />
        )}
        <Shortcut.Handler
          command={HOLD_COMMAND}
          onRun={() => void methods.hold(!scrolling)}
        />
        {undoRedo != null && (
          <>
            <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undoRedo.undo} />
            <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={undoRedo.redo} />
          </>
        )}
        {blank && (
          <Status.Loading
            aria-label="Loading entries"
            className={CSS.BE("log", "blank")}
          >
            <Status.Orbital />
          </Status.Loading>
        )}
        {loading && !blank && (
          <Icon.Loading aria-label="Loading" className={CSS.BE("log", "loading")} />
        )}
        <UnseenContext value={unseen}>
          <SearchedToContext
            value={
              searchedTo === ""
                ? ""
                : new TimeStamp(BigInt(searchedTo)).toString("dateTime", timeZone)
            }
          >
            {empty && emptyContent}
            <JumpContext value={{ jump, status: jumpStatus }}>{children}</JumpContext>
          </SearchedToContext>
        </UnseenContext>
      </div>
    </Menu.ContextMenu>
  );
};
