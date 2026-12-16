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
import { Haul } from "@synnaxlabs/lyra/haul";
import { useCombinedRefs, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { bounds, box, strings, TimeRange, TimeStamp, type xy } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useEffect, useRef } from "react";

import { CSS } from "@/css";
import type { log } from "@/log/aether";
import { use, type UseProps } from "@/log/use";
import { Ranger } from "@/ranger";
import { Canvas } from "@/vis/canvas";

/** Selects every line of the log. */
export const SELECT_ALL_COMMAND = "log_select_all";
/** Clears the selection of the log. */
export const CLEAR_SELECTION_COMMAND = "log_clear_selection";
/** Pauses or resumes the scrolling of the log. */
export const HOLD_COMMAND = "log_toggle_hold";

const [SeekContext, useSeekContext] = context.create<(time: TimeStamp) => void>({
  displayName: "Log.SeekContext",
  providerName: "Log.Base",
});

/** Returns a function that pauses the enclosing log at a time. */
export const useSeek = (): ((time: TimeStamp) => void) => useSeekContext("Log.useSeek");

// The width from the right edge of a log where a press grabs the scrollbar.
const SCROLLBAR_HIT_WIDTH = 12;

// Returns where the thumb sits on its track, from 0 to 1, when the pointer holding it
// grab pixels below its top is y pixels below the top of the region.
const progressAt = (
  y: number,
  grab: number,
  thumb: log.Thumb,
  regionHeight: number,
): number => {
  const travel = regionHeight - thumb.height;
  if (travel <= 0) return 0;
  return bounds.clamp({ lower: 0, upper: 1 }, (y - grab) / travel);
};

// Holds the count of lines that streamed in since the enclosing log paused.
const [NewLinesContext, useNewLines] = context.create({
  defaultValue: 0,
  displayName: "Log.NewLines",
});
export { useNewLines };

// A planned range has no start to go to. A range picker drags a range with no data.
const startedRanges = (items: Haul.Item[]): Ranger.HaulItem[] =>
  Ranger.filterHaulItems(items).filter(
    ({ data }) =>
      data != null && !new TimeRange(data.timeRange).start.equals(TimeStamp.MAX),
  );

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
  /** When set, a range dropped on the log pauses it at the range start, then calls
   * this with the range. */
  onDropRange?: (range: TimeRange) => void;
  /** Takes the items of a drop on the log that are not ranges. */
  drop?: Pick<Haul.UseDropProps, "canDrop" | "onDrop">;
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
  emptyContent = EMPTY_CONTENT,
  color,
  telem,
  extraContextMenuItems,
  undoRedo,
  hold,
  onHold,
  position,
  onLeave,
  range,
  onDropRange,
  drop,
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
    color,
    telem,
    hold,
    onHold,
    position,
    onLeave,
    range,
  });

  const { scrolling, empty, loading, blank, selectionStart, selectionEnd, newLines } =
    state;

  const seek = (time: TimeStamp) => methods.seek(time.valueOf().toString());

  const canDropRange: Haul.CanDrop = ({ items }) =>
    onDropRange != null && startedRanges(items).length > 0;
  const dropProps = Haul.useDropTarget({
    type: "log",
    canDrop: (state) => canDropRange(state) || (drop?.canDrop(state) ?? false),
    onDrop: (props) => {
      const taken = drop?.canDrop(props) === true ? drop.onDrop(props) : [];
      const [range] = startedRanges(props.items);
      if (range == null || onDropRange == null) return taken;
      const timeRange = new TimeRange(range.data.timeRange);
      seek(timeRange.start);
      onDropRange(timeRange);
      return [...taken, range];
    },
  });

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

  const stopThumbDragRef = useRef<(() => void) | null>(null);
  useEffect(() => () => stopThumbDragRef.current?.(), []);

  // A press on the thumb drags it. A press on the track moves the thumb's middle there.
  // Either seeks on release unless the thumb did not move. A lost focus cancels.
  const dragThumb = (e: React.MouseEvent, thumb: log.Thumb): void => {
    const { region } = state;
    const y = (clientY: number): number => clientY - box.top(region);
    const pressed = y(e.clientY);
    const onThumb = pressed >= thumb.top && pressed <= thumb.top + thumb.height;
    const grab = onThumb ? pressed - thumb.top : thumb.height / 2;
    const regionHeight = box.height(region);
    const pressedAt = progressAt(pressed, grab, thumb, regionHeight);
    let progress = pressedAt;
    let moved = !onThumb;
    const drag = (clientY: number): void => {
      const next = progressAt(y(clientY), grab, thumb, regionHeight);
      if (next !== pressedAt) moved = true;
      progress = next;
      setState((s) => ({ ...s, dragProgress: next }));
    };
    const stop = (): void => {
      window.removeEventListener("mousemove", handleMove);
      window.removeEventListener("mouseup", handleUp);
      window.removeEventListener("blur", handleCancel);
      stopThumbDragRef.current = null;
    };
    const end = (seek: boolean): void => {
      stop();
      setState((s) => ({ ...s, dragProgress: -1 }));
      if (seek && moved) methods.seekProgress(progress);
    };
    const handleUp = (): void => end(true);
    const handleCancel = (): void => end(false);
    // A release outside the window arrives only as a move with no button down.
    const handleMove = (move: MouseEvent): void => {
      if (move.buttons === 0) return handleUp();
      drag(move.clientY);
    };
    stopThumbDragRef.current?.();
    drag(e.clientY);
    window.addEventListener("mousemove", handleMove);
    window.addEventListener("mouseup", handleUp);
    window.addEventListener("blur", handleCancel);
    stopThumbDragRef.current = stop;
  };

  // The worker selects on a press, and the drag moves the end of the selection.
  const handleMouseDown = (e: React.MouseEvent) => {
    if (e.button !== 0) return;
    if (
      state.thumb != null &&
      e.clientX >= box.right(state.region) - SCROLLBAR_HIT_WIDTH
    )
      return dragThumb(e, state.thumb);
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
  const hasSelection = selected && !empty && !blank;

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
        {...dropProps}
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
        <NewLinesContext value={newLines}>
          <SeekContext value={seek}>{empty ? emptyContent : children}</SeekContext>
        </NewLinesContext>
      </div>
    </Menu.ContextMenu>
  );
};
