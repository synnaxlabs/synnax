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
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, deep, type link, runtime, strings, xy } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useEffect, useRef, useState } from "react";

import { CSS } from "@/css";
import { log } from "@/log/aether";
import { use, type UseProps } from "@/log/use";
import { Canvas } from "@/vis/canvas";

export const PAUSE_TRIGGER: Triggers.Trigger = ["H"];

type Mode = "selectAll" | "clearSelection" | "togglePause" | "default";

const TRIGGER_CONFIG: Triggers.ModeConfig<Mode> = {
  defaultMode: "default",
  modes: {
    selectAll: [["Control", "A"]],
    clearSelection: [Triggers.ESCAPE],
    togglePause: [PAUSE_TRIGGER],
    default: [],
  },
};

const FLATTENED_TRIGGERS = Triggers.flattenConfig(TRIGGER_CONFIG);

// Control with a click opens the context menu on macOS, so Meta opens a link there.
const LINK_KEY = runtime.getOS() === "macOS" ? "metaKey" : "ctrlKey";

// Pixels the log scrolls per frame for each pixel a selection drag is past its edge.
const EDGE_SCROLL_RATE = 0.2;

// Holds the count of lines that streamed in since the enclosing log paused.
const [NewLinesContext, useNewLines] = context.create({
  defaultValue: 0,
  displayName: "Log.NewLines",
});
export { useNewLines };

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

interface TargetProps {
  // The boxes of the link, from the top left of the log.
  regions: box.Box[];
  color: string;
  target: string;
}

// Underlines the link below the pointer, and shows where it goes in a tooltip.
const Target = ({ regions, color, target }: TargetProps): ReactElement => {
  const [anchor, setAnchor] = useState<HTMLSpanElement | null>(null);
  return (
    <>
      {regions.map((region, i) => (
        <span
          key={`${box.left(region)},${box.top(region)}`}
          ref={i === 0 ? setAnchor : undefined}
          className={CSS.BE("log", "link")}
          style={{ ...box.css(region), color }}
        />
      ))}
      {anchor != null && (
        <Tooltip.Frame anchor={anchor} className={CSS.BE("log", "target")}>
          <Text.Text level="small" variant="code" color={11}>
            {target}
          </Text.Text>
        </Tooltip.Frame>
      )}
    </>
  );
};

export interface BaseProps extends UseProps, Omit<Flex.BoxProps, "color"> {
  emptyContent?: ReactElement;
  extraContextMenuItems?: ReactNode;
  /** When set, the context menu offers undo and redo for the host document. */
  undoRedo?: Menu.UndoRedoItemsProps;
  enableTriggers?: Triggers.Condition;
  /** Called with the link on a click with Meta on macOS, or Control elsewhere. */
  onLinkOpen?: (link: link.Link) => void | Promise<void>;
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
  enableTriggers,
  hold,
  onHold,
  position,
  onLeave,
  onLinkOpen,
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
  });

  const {
    scrolling,
    empty,
    loading,
    blank,
    selectionStart,
    selectionEnd,
    rowEntries,
    region,
    links,
    newLines,
  } = state;

  const setHold = (hold: boolean) => {
    setState((s) => ({ ...s, scrolling: hold }));
    onHold?.(hold);
  };

  const resizeRef = Canvas.useRegion((b) => setState((s) => ({ ...s, region: b })));
  const containerRef = useRef<HTMLDivElement>(null);
  const combinedRef = useCombinedRefs(resizeRef, containerRef);

  const stateRef = useSyncedRef(state);
  const pointerYRef = useRef(0);
  const frameRef = useRef<number | null>(null);
  const detachDragRef = useRef<(() => void) | null>(null);
  useEffect(() => () => detachDragRef.current?.(), []);
  const [hovered, setHovered] = useState<(typeof links)[number]>();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  // A link that moved since the hover can sit over other text now.
  const hoveredLink = links.find((l) => deep.equal(l, hovered));

  // The row of the view at the pointer, counted from the top.
  const rowAt = (clientY: number): number => {
    const { computedLineHeight, region } = stateRef.current;
    if (computedLineHeight <= 0) return 0;
    return Math.max(
      0,
      Math.floor((clientY - box.top(region) - 6) / computedLineHeight),
    );
  };

  const mouseYToEntryIndex = (clientY: number): number => {
    const { rowEntries, visibleStart } = stateRef.current;
    const row = rowAt(clientY);
    if (rowEntries.length === 0) return visibleStart + row;
    return rowEntries[Math.min(row, rowEntries.length - 1)];
  };

  const scrollPastEdge = () => {
    frameRef.current = null;
    const y = pointerYRef.current;
    const { region, scrolling } = stateRef.current;
    const past = Math.min(0, y - box.top(region)) + Math.max(0, y - box.bottom(region));
    if (past === 0) return;
    if (past < 0 && !scrolling) setHold(true);
    setState((s) => ({
      ...s,
      wheelPos: s.wheelPos - past * EDGE_SCROLL_RATE,
      selectionEnd: log.selectRow(rowAt(y)),
    }));
    frameRef.current = requestAnimationFrame(scrollPastEdge);
  };

  const startDrag = (clientY: number) => {
    pointerYRef.current = clientY;
    const handleMove = (e: MouseEvent) => {
      // A release outside the window sends no mouseup.
      if ((e.buttons & 1) === 0) {
        stop();
        return;
      }
      pointerYRef.current = e.clientY;
      setState((s) => ({ ...s, selectionEnd: log.selectRow(rowAt(e.clientY)) }));
      if (frameRef.current == null)
        frameRef.current = requestAnimationFrame(scrollPastEdge);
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
      setState((s) => ({ ...s, selecting: false }));
    };
    detachDragRef.current?.();
    detachDragRef.current = detach;
    setState((s) => ({ ...s, selecting: true }));
    window.addEventListener("mousemove", handleMove);
    window.addEventListener("mouseup", stop);
    window.addEventListener("blur", stop);
  };

  const linkAt = (e: React.MouseEvent) => {
    // A child of the log, such as its controls, covers the links below it.
    if (e.target !== e.currentTarget) return undefined;
    const point = { x: e.clientX, y: e.clientY };
    return links.find(({ regions }) => regions.some((r) => box.contains(r, point)));
  };

  const handleMouseDown = (e: React.MouseEvent) => {
    if (e.button !== 0) return;
    const clicked = e[LINK_KEY] ? linkAt(e) : undefined;
    if (clicked != null)
      return handleError(
        async () => await onLinkOpen?.({ kind: clicked.kind, target: clicked.target }),
        "Failed to open link",
      );
    const idx = mouseYToEntryIndex(e.clientY);
    startDrag(e.clientY);
    if (e.shiftKey) setState((s) => ({ ...s, selectionEnd: idx }));
    else
      setState((s) => {
        if (s.selectionStart === idx && s.selectionEnd === idx)
          return { ...s, selectionStart: -1, selectionEnd: -1 };
        return { ...s, selectionStart: idx, selectionEnd: idx };
      });
  };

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

  Triggers.use({
    triggers: FLATTENED_TRIGGERS,
    enabled: enableTriggers,
    callback: ({ triggers, stage }: Triggers.UseEvent) => {
      if (stage !== "start") return;
      const mode = Triggers.determineMode(TRIGGER_CONFIG, triggers);
      if (mode === "selectAll")
        setState((s) => ({
          ...s,
          selectionStart: 0,
          selectionEnd: log.SELECT_ALL_END,
        }));
      else if (mode === "clearSelection")
        setState((s) => ({ ...s, selectionStart: -1, selectionEnd: -1 }));
      else if (mode === "togglePause") setHold(!scrolling);
    },
  });

  const { className: menuClassName, ...menuProps } = Menu.useContextMenu();
  const hasSelection =
    selectionStart >= 0 && selectionEnd >= 0 && rowEntries.length > 0;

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
        trigger={Triggers.COPY}
        triggerIndicator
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
        className={CSS.cls(
          CSS.B("log"),
          hoveredLink != null && CSS.BM("log", "link-hovered"),
          className,
        )}
        onWheel={(e) => {
          if (e.deltaY < 0 && !scrolling) setHold(true);
          setState((s) => ({ ...s, wheelPos: s.wheelPos - e.deltaY }));
        }}
        onMouseDown={handleMouseDown}
        onMouseMove={(e) => setHovered(linkAt(e))}
        onMouseLeave={() => setHovered(undefined)}
        onCopy={(e) => {
          if (!hasSelection) return;
          e.preventDefault();
          copyToClipboard();
        }}
        onContextMenu={menuProps.open}
        {...rest}
      >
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
          {empty ? emptyContent : children}
        </NewLinesContext>
        {hoveredLink != null && (
          <Target
            regions={hoveredLink.regions.map((r) =>
              box.translate(r, xy.scale(box.topLeft(region), -1)),
            )}
            color={hoveredLink.color}
            target={hoveredLink.target}
          />
        )}
      </div>
    </Menu.ContextMenu>
  );
};
