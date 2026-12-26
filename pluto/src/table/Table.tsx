// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { table } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { box, math, xy } from "@synnaxlabs/x";
import {
  type ComponentPropsWithRef,
  type ReactElement,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { Channel } from "@/channel";
import { CSS } from "@/css";
import { AddCountControl } from "@/table/AddCountControl";
import { table as aetherTable } from "@/table/aether";
import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { useClipboard } from "@/table/clipboard";
import { ERASE_COMMAND } from "@/table/commands";
import { ContextMenu } from "@/table/contextMenu";
import { DragOver, Droppable } from "@/table/dragOver";
import type { RowFormat } from "@/table/format";
import { Indicator } from "@/table/indicator";
import {
  addCols,
  addRows,
  BASE_COL_SIZE,
  BASE_ROW_SIZE,
  type InsertOptions,
} from "@/table/insert";
import { Move } from "@/table/move";
import {
  cellsInRegion,
  findCellPosition,
  nextCellPosition,
  type RowLayout,
  useColumns,
  useDispatch,
  useFormats,
  useGetCurrent,
  useGridlines,
  useRedo,
  useRows,
  useUndo,
} from "@/table/queries";
import { Row } from "@/table/Row";
import { Selection } from "@/table/selection";
import { useKey } from "@/table/Suspended";
import { type DropArea, useDropChannels } from "@/table/useDropChannels";
import { Canvas } from "@/vis/canvas";

const NAV_KEYS = new Set(["Tab", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"]);

const NONE_HIDDEN: string[] = [];
const CELL_SELECTOR = `.${CSS.BE("table", "cell")}`;
const NO_CELLS: string[] = [];

// cellKeyOf returns the key of the cell that holds an event target, if any.
const cellKeyOf = (target: EventTarget | null): string | undefined => {
  const el =
    target instanceof Node && !(target instanceof Element)
      ? target.parentElement
      : target;
  if (!(el instanceof Element)) return undefined;
  return el.closest(CELL_SELECTOR)?.id;
};

// fullySelectedRows returns the keys of the rows whose every cell is selected.
const fullySelectedRows = (rows: RowLayout[], selected: string[]): string[] => {
  const set = new Set(selected);
  return rows.flatMap((row) =>
    row.cells.length > 0 && row.cells.every((k) => set.has(k)) ? [row.key] : [],
  );
};

// fullySelectedCols returns the keys of the columns whose every cell is selected.
const fullySelectedCols = (
  rows: RowLayout[],
  columns: table.Column[],
  selected: string[],
): string[] => {
  const set = new Set(selected);
  return columns.flatMap((col, x) =>
    rows.length > 0 && rows.every((row) => set.has(row.cells[x])) ? [col.key] : [],
  );
};

// displacedCells returns the keys of the cells a move shifts out of place.
const displacedCells = (
  rows: RowLayout[],
  rowShifts: number[] | undefined,
  colShifts: number[] | undefined,
): string[] => {
  if (rowShifts == null && colShifts == null) return NONE_HIDDEN;
  const keys: string[] = [];
  rows.forEach((row, y) =>
    row.cells.forEach((cellKey, x) => {
      if ((rowShifts?.[y] ?? 0) !== 0 || (colShifts?.[x] ?? 0) !== 0)
        keys.push(cellKey, Cell.redlineKey(cellKey), Cell.stateKey(cellKey));
    }),
  );
  return keys;
};

// centerOffset returns where the frame starts along one axis to center the cells. The
// indicators take no part, so the cells keep their place when they show or hide.
const centerOffset = (space: number, cells: number, indicatorSize: number): number =>
  Math.max(0, Math.floor((space - cells) / 2) - indicatorSize);

// arrange returns the items in the order that a move in progress gives them.
const arrange = <T,>(items: T[], move: Move.Plan | null): T[] =>
  move == null ? items : Move.order(items.length, move).map((i) => items[i]);

const arrangeCells = (rows: RowFormat[], move: Move.Plan | null): RowFormat[] =>
  move == null ? rows : rows.map((r) => ({ ...r, cells: arrange(r.cells, move) }));

export interface TableProps
  extends
    Omit<ComponentPropsWithRef<"div">, "onCopy" | "onPaste" | "onContextMenu">,
    Pick<z.infer<typeof aetherTable.Table.stateZ>, "visible"> {
  // selected is the set of cell keys currently selected. The component never owns
  // selection state itself; it only reflects this prop visually and emits
  // onSelectionChange in response to user gestures.
  selected?: string[];
  // onSelectionChange fires when a user interaction would alter the selection. The
  // component computes the next array (including shift-click region geometry) and hands
  // it to the consumer to store.
  onSelectionChange?: (next: string[]) => void;
  // editable gates whether cell content edits, resize gestures, select gestures,
  // structural mutations (add/remove row/col, paste, clear), and the in-menu structural
  // items fire.
  editable?: boolean;
  // onEditableChange, when defined, surfaces a "Enable/Disable editing" item in the
  // context menu. The callback receives the toggled value.
  onEditableChange?: (editable: boolean) => void;
  // showIndicators controls whether the row and column indicator strips render.
  // Defaults to true. Consumers typically force this to true while editable is true so
  // structural controls remain reachable, and let it follow a persistent preference
  // otherwise.
  showIndicators?: boolean;
  // onShowIndicatorsChange, when defined, surfaces a Show / Hide indicators item in the
  // context menu while editable is false. The callback receives the next visibility
  // value.
  onShowIndicatorsChange?: (next: boolean) => void;
  /**
   * Centers the cells in the container. The indicators do not move them, unless the
   * space beside the cells is too small to hold the indicators. No effect on an axis
   * the table overflows.
   */
  centered?: boolean;
  /** When defined, surfaces a Center / Align item in the context menu. */
  onCenteredChange?: (next: boolean) => void;
  /** Whether the user may command hardware. When false, the menu offers no control. */
  canCommand?: boolean;
  // extraMenuItems is appended to the default context menu items so consumers can add
  // app-specific entries (e.g. "Reload Console").
  extraMenuItems?: ReactNode;
}

export const Table = ({
  selected = [],
  onSelectionChange,
  editable = false,
  onEditableChange,
  showIndicators = true,
  onShowIndicatorsChange,
  centered = false,
  onCenteredChange,
  canCommand,
  extraMenuItems,
  visible,
  className,
  ...rest
}: TableProps): ReactElement => {
  const key = useKey();
  const rows = useRows({ key });
  const columns = useColumns({ key });
  const { dispatch } = useDispatch();
  const formats = useFormats({ key });
  const gridlines = useGridlines({ key });
  const { sizes } = Theming.use();
  const strokeOptions = {
    gridlines: gridlines === "always" || (gridlines === "editing" && editable),
    indicators: showIndicators,
  };
  const strokes = Borders.construct(formats, strokeOptions);
  const bottomInsets = Borders.bottomInsets(strokes);
  const corners = Borders.corners(strokes, {
    indicators: showIndicators,
    radius: sizes.border.radius.small * sizes.base,
  });

  const getCurrent = useGetCurrent({ key });

  const addRow = (options: InsertOptions) => {
    const current = getCurrent();
    if (current != null) dispatch({ key, actions: addRows(current, options) });
  };
  const addCol = (options: InsertOptions) => {
    const current = getCurrent();
    if (current != null) dispatch({ key, actions: addCols(current, options) });
  };
  const removeRow = (keys: string[]) => {
    if (keys.length === 0) return;
    dispatch({
      key,
      actions: keys.map((rowKey) => table.removeRow({ key: rowKey })),
    });
  };
  const removeCol = (keys: string[]) => {
    if (keys.length === 0) return;
    dispatch({
      key,
      actions: keys.map((colKey) => table.removeCol({ key: colKey })),
    });
  };
  const eraseSelected = (selected: string[]) => {
    if (selected.length === 0) return;
    dispatch({
      key,
      actions: [
        table.eraseCells({
          cells: selected,
          template: Cell.defaultConfig("text"),
        }),
      ],
    });
  };
  const { undo } = useUndo({ key });
  const { redo } = useRedo({ key });

  const handlePaste = (overwritten: string[]) => {
    if (overwritten.length !== 0) onSelectionChange?.(overwritten);
  };
  const { onCopy, onPaste } = useClipboard({
    key,
    selected,
    onPaste: handlePaste,
  });

  const menuProps = Menu.useContextMenu();
  const renderMenu = ({ keys }: Menu.ContextMenuMenuProps) => (
    <ContextMenu.Default
      resourceKey={key}
      targetID={keys[0] ?? null}
      selected={selected}
      editable={editable}
      onEditableChange={onEditableChange}
      showIndicators={showIndicators}
      onShowIndicatorsChange={onShowIndicatorsChange}
      centered={centered}
      onCenteredChange={onCenteredChange}
      canCommand={canCommand}
      onAddRow={addRow}
      onAddCol={addCol}
      onRemoveRow={removeRow}
      onRemoveCol={removeCol}
      onEraseCells={eraseSelected}
      extra={extraMenuItems}
    />
  );

  const { path, setState, subscribe, getSnapshot } = Aether.useLifecycle({
    type: aetherTable.Table.TYPE,
    schema: aetherTable.Table.stateZ,
    initialState: { region: box.ZERO, visible },
  });

  useEffect(() => setState((s) => ({ ...s, visible })), [visible]);

  // The browser reports a size right before it paints. React renders a store change
  // before that paint and a state update after it, so state would draw a centered table
  // at the top left for one frame.
  const width = useSyncExternalStore(subscribe, () => box.width(getSnapshot().region));
  const height = useSyncExternalStore(subscribe, () =>
    box.height(getSnapshot().region),
  );
  const canvasRef = Canvas.useRegion((region) => setState((s) => ({ ...s, region })));

  const handleScroll = ({
    currentTarget: { scrollLeft, scrollTop },
  }: React.UIEvent<HTMLDivElement>) =>
    setState((s) => ({ ...s, scroll: { x: scrollLeft, y: scrollTop } }));

  const selectedRef = useSyncedRef(selected);
  const lastSelectedRef = useRef<string | null>(null);
  const rowsRef = useSyncedRef(rows);
  const tableElRef = useRef<HTMLTableElement>(null);

  // An add or a move gives the table the focus and anchors keys on what it selects.
  const focusSelection = (cells: string[]): void => {
    tableElRef.current?.focus({ preventScroll: true });
    lastSelectedRef.current = cells.at(-1) ?? null;
    onSelectionChange?.(cells);
  };
  const dropChannels = useDropChannels({ onSelectionChange: focusSelection });
  const [enteredCell, setEnteredCell] = useState<string | null>(null);
  const [area, setArea] = useState<DropArea>("rows");
  // areaOf returns where a drop outside the cells goes: a new column when the pointer
  // is further right of the table than below it, or else new rows.
  const areaOf = ({ clientX, clientY }: React.DragEvent): DropArea => {
    const b = tableElRef.current?.getBoundingClientRect();
    if (b == null) return "rows";
    const right = clientX - b.right;
    return right > 0 && right > clientY - b.bottom ? "column" : "rows";
  };
  const {
    "data-droppable": droppable,
    "data-drag-over": dragOver,
    onDragEnter,
    ...dropProps
  } = Haul.useDropTarget({
    type: "Table",
    key,
    canDrop: (props) => editable && Channel.canDropHaulItem(props),
    onDrop: ({ items, event }) => {
      const channels = Channel.filterHaulItems(items);
      const cell = cellKeyOf(event?.target ?? null);
      dropChannels(
        channels.map((c) => c.key),
        cell != null ? { cell } : event != null ? areaOf(event) : "rows",
      );
      return channels;
    },
    onDragOver: ({ event }) => {
      if (event != null) setArea(areaOf(event));
    },
  });
  const handleDragEnter = (e: React.DragEvent): void => {
    setEnteredCell(cellKeyOf(e.target) ?? null);
    onDragEnter(e);
  };
  // During a drag that the table can take, each cell that takes a channel and a
  // placeholder row and column show the light drop highlight. The one under the drag
  // shows the strong one.
  const dragOverCell = dragOver === true ? enteredCell : null;
  const dragOverSurface = dragOver === true && enteredCell == null;
  const dropRow = dragOverSurface && area === "rows";
  const dropCol = dragOverSurface && area === "column";

  const selectedRows = fullySelectedRows(rows, selected);
  const selectedCols = fullySelectedCols(rows, columns, selected);

  // A move selects what it moved. Cell keys travel with their row or column, so the
  // keys read before the dispatch name the cells at their new position.
  const finishMove = (cells: string[], actions: table.Action[]): void => {
    if (actions.length > 0) dispatch({ key, actions });
    focusSelection(cells);
  };
  const rowMove = Move.use({
    direction: "y",
    items: rows,
    selected: selectedRows,
    ref: tableElRef,
    onMove: (move) =>
      finishMove(
        move.indices.flatMap((y) => rows[y].cells),
        Move.steps(move).map(({ from, to }) =>
          table.moveRow({ key: rows[from].key, to }),
        ),
      ),
  });
  const colMove = Move.use({
    direction: "x",
    items: columns,
    selected: selectedCols,
    ref: tableElRef,
    onMove: (move) =>
      finishMove(
        rows.flatMap((row) => move.indices.flatMap((x) => row.cells[x] ?? [])),
        Move.steps(move).map(({ from, to }) =>
          table.moveCol({ key: columns[from].key, to }),
        ),
      ),
  });
  // A method call would make the whole move object, new on each render, a dependency.
  const consumeRowMoved = rowMove.consumeMoved;
  const consumeColMoved = colMove.consumeMoved;

  const rowSizes = rows.map((r) => r.size);
  const totalRow = math.sum(rowSizes);
  const colSizes = columns.map((c) => c.size);
  const totalCol = math.sum(colSizes);
  const rowShifts = rowMove.move == null ? undefined : Move.shifts(rows, rowMove.move);
  const colShifts =
    colMove.move == null ? undefined : Move.shifts(columns, colMove.move);
  // The lines take the order that a move previews, as its cells do.
  const { move: movedRows } = rowMove;
  const { move: movedCols } = colMove;
  const drawnRows = arrange(rowSizes, movedRows);
  const drawnCols = arrange(colSizes, movedCols);
  const drawnFormats = arrangeCells(arrange(formats, movedRows), movedCols);
  const drawnStrokes = Borders.construct(drawnFormats, strokeOptions);
  // The canvas does not slide, so value cells a move displaces draw nothing until it
  // ends.
  const hidden = displacedCells(rows, rowShifts, colShifts);
  useEffect(() => setState((s) => ({ ...s, hidden })), [hidden]);

  const tableHasFocus = (): boolean =>
    tableElRef.current?.contains(document.activeElement) === true;

  const handleCellSelect = (cellKey: string, ev: React.MouseEvent) => {
    if (!editable) return;
    tableElRef.current?.focus({ preventScroll: true });
    const { shiftKey, ctrlKey, metaKey, type } = ev;
    if (type === "contextmenu" && selectedRef.current.includes(cellKey)) return;
    if (shiftKey && lastSelectedRef.current != null) {
      const start = findCellPosition(rowsRef.current, lastSelectedRef.current);
      const end = findCellPosition(rowsRef.current, cellKey);
      if (start != null && end != null) {
        onSelectionChange?.(cellsInRegion(rowsRef.current, start, end));
        return;
      }
    }
    if (ctrlKey || metaKey) {
      const next = new Set(selectedRef.current);
      if (next.has(cellKey)) next.delete(cellKey);
      else next.add(cellKey);
      lastSelectedRef.current = cellKey;
      onSelectionChange?.(Array.from(next));
      return;
    }
    lastSelectedRef.current = cellKey;
    onSelectionChange?.([cellKey]);
  };

  const handleRowSelect = (index: number, ev: React.MouseEvent) => {
    if (!editable || consumeRowMoved()) return;
    tableElRef.current?.focus({ preventScroll: true });
    const row = rowsRef.current[index];
    if (row == null) return;
    const { shiftKey, ctrlKey, metaKey, type } = ev;
    if (
      type === "contextmenu" &&
      row.cells.every((k) => selectedRef.current.includes(k))
    )
      return;
    if (shiftKey && lastSelectedRef.current != null) {
      const anchor = findCellPosition(rowsRef.current, lastSelectedRef.current);
      if (anchor != null) {
        const minY = Math.min(anchor.y, index);
        const maxY = Math.max(anchor.y, index);
        const cells: string[] = [];
        for (let y = minY; y <= maxY; y++)
          for (const k of rowsRef.current[y]?.cells ?? []) cells.push(k);
        lastSelectedRef.current = row.cells.at(-1) ?? null;
        onSelectionChange?.(cells);
        return;
      }
    }
    if (ctrlKey || metaKey) {
      const next = new Set(selectedRef.current);
      for (const k of row.cells) next.add(k);
      lastSelectedRef.current = row.cells.at(-1) ?? null;
      onSelectionChange?.(Array.from(next));
      return;
    }
    lastSelectedRef.current = row.cells.at(-1) ?? null;
    onSelectionChange?.(row.cells);
  };

  const handleColSelect = (index: number, ev: React.MouseEvent) => {
    if (!editable || consumeColMoved()) return;
    tableElRef.current?.focus({ preventScroll: true });
    const colCells = rowsRef.current
      .map((r) => r.cells[index])
      .filter((k): k is string => k != null);
    const { shiftKey, ctrlKey, metaKey, type } = ev;
    if (
      type === "contextmenu" &&
      colCells.every((k) => selectedRef.current.includes(k))
    )
      return;
    if (shiftKey && lastSelectedRef.current != null) {
      const anchor = findCellPosition(rowsRef.current, lastSelectedRef.current);
      if (anchor != null) {
        const minX = Math.min(anchor.x, index);
        const maxX = Math.max(anchor.x, index);
        const cells: string[] = [];
        for (const row of rowsRef.current)
          for (let x = minX; x <= maxX; x++) {
            const k = row.cells[x];
            if (k != null) cells.push(k);
          }
        lastSelectedRef.current = colCells.at(-1) ?? null;
        onSelectionChange?.(cells);
        return;
      }
    }
    if (ctrlKey || metaKey) {
      const next = new Set(selectedRef.current);
      for (const k of colCells) next.add(k);
      lastSelectedRef.current = colCells.at(-1) ?? null;
      onSelectionChange?.(Array.from(next));
      return;
    }
    lastSelectedRef.current = colCells.at(-1) ?? null;
    onSelectionChange?.(colCells);
  };

  const handleRowResize = (size: number, rowKey: string) => {
    if (editable) dispatch({ key, actions: [table.resizeRow({ key: rowKey, size })] });
  };

  const handleColResize = (size: number, colKey: string) => {
    if (editable) dispatch({ key, actions: [table.resizeCol({ key: colKey, size })] });
  };

  const handleSelectAll = () => {
    if (!editable) return;
    tableElRef.current?.focus({ preventScroll: true });
    const all: string[] = [];
    for (const row of rowsRef.current) for (const k of row.cells) all.push(k);
    lastSelectedRef.current = all.at(-1) ?? null;
    onSelectionChange?.(all);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTableElement>) => {
    if (!editable) return;
    const { key } = e;
    if (!NAV_KEYS.has(key)) return;
    if (isInputOrContentEditable(e)) {
      // Arrow keys move the caret. Tab commits the edit and moves to the next cell.
      if (key !== "Tab") return;
      tableElRef.current?.focus({ preventScroll: true });
    }
    const anchor = lastSelectedRef.current;
    if (anchor == null) return;
    const pos = findCellPosition(rowsRef.current, anchor);
    if (pos == null) return;
    e.preventDefault();
    let next: xy.XY | null = null;
    if (key === "Tab")
      next = nextCellPosition(rowsRef.current, pos, e.shiftKey ? -1 : 1);
    else if (key === "ArrowRight" && pos.x + 1 < rowsRef.current[pos.y].cells.length)
      next = { x: pos.x + 1, y: pos.y };
    else if (key === "ArrowLeft" && pos.x > 0) next = { x: pos.x - 1, y: pos.y };
    else if (key === "ArrowDown" && pos.y + 1 < rowsRef.current.length)
      next = { x: pos.x, y: pos.y + 1 };
    else if (key === "ArrowUp" && pos.y > 0) next = { x: pos.x, y: pos.y - 1 };
    if (next == null) return;
    const nextKey = rowsRef.current[next.y]?.cells[next.x];
    if (nextKey == null) return;
    lastSelectedRef.current = nextKey;
    onSelectionChange?.([nextKey]);
  };

  const tableStyle = { width: totalCol, height: totalRow };

  const indicatorSize = showIndicators ? Indicator.SIZE : 0;
  // One offset feeds the frame's translate and the canvas.
  const liveOffset = centered
    ? {
        x: centerOffset(width, totalCol, indicatorSize),
        y: centerOffset(height, totalRow, indicatorSize),
      }
    : xy.ZERO;
  // A live offset would slide a dragged edge out from under the cursor.
  const [held, setHeld] = useState<xy.XY | null>(null);
  const handlePointerDown = () => {
    if (!centered) return;
    setHeld(liveOffset);
    const listening = new AbortController();
    const release = (): void => {
      listening.abort();
      setHeld(null);
    };
    window.addEventListener("pointerup", release, { signal: listening.signal });
    window.addEventListener("pointercancel", release, { signal: listening.signal });
  };
  // A drag that ends on the blank space also clicks it, so a click counts only when its
  // press was there too.
  const pressedRef = useRef<EventTarget | null>(null);
  const handlePress = ({ target }: React.PointerEvent) => {
    pressedRef.current = target;
  };
  const handleBlankClick = ({ target, currentTarget }: React.MouseEvent) => {
    if (!editable || target !== currentTarget || target !== pressedRef.current) return;
    lastSelectedRef.current = null;
    if (selected.length > 0) onSelectionChange?.([]);
  };
  const offset = centered ? (held ?? liveOffset) : xy.ZERO;
  const { x: offsetX, y: offsetY } = offset;
  // The canvas moves the whole table, so a new offset renders no cell again.
  useLayoutEffect(
    () => setState((s) => ({ ...s, offset: { x: offsetX, y: offsetY } })),
    [offsetX, offsetY],
  );
  const frameStyle =
    offset.x === 0 && offset.y === 0
      ? undefined
      : { transform: `translate(${offset.x}px, ${offset.y}px)` };

  const rowYs: number[] = [];
  let rowYCursor = indicatorSize;
  for (const row of rows) {
    rowYs.push(rowYCursor);
    rowYCursor += row.size;
  }
  return (
    <div
      className={CSS.cls(CSS.B("table-surface"), className)}
      onContextMenu={menuProps.open}
      {...dropProps}
      onDragEnter={handleDragEnter}
      {...rest}
    >
      <div ref={canvasRef} className={CSS.BE("table-surface", "canvas")} />
      {editable && (
        <>
          <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undo} />
          <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={redo} />
          {/* Erase keys act only from the table, so Delete elsewhere in the tab cannot
          wipe cells. */}
          {selected.length > 0 && (
            <Shortcut.Area active keysActive={tableHasFocus}>
              <Shortcut.Handler
                command={ERASE_COMMAND}
                onRun={() => eraseSelected(selected)}
              />
            </Shortcut.Area>
          )}
        </>
      )}
      <div
        className={CSS.BE("table-surface", "scroll")}
        onScroll={handleScroll}
        onPointerDownCapture={handlePress}
        onClick={handleBlankClick}
      >
        <div
          className={CSS.cls(
            CSS.B("table-frame"),
            CSS.editable(editable),
            (rowShifts != null || colShifts != null) && CSS.BM("table-frame", "moving"),
            droppable === true && CSS.BM("table-frame", "droppable"),
          )}
          style={frameStyle}
          onPointerDown={handlePointerDown}
          onClick={handleBlankClick}
        >
          <Menu.ContextMenu menu={renderMenu} {...menuProps}>
            <table
              ref={tableElRef}
              className={CSS.cls(CSS.B("table"), menuProps.className)}
              style={tableStyle}
              onCopy={onCopy}
              onPaste={editable ? onPaste : undefined}
              onKeyDown={handleKeyDown}
              tabIndex={-1}
            >
              <tbody>
                <Aether.Composite path={path}>
                  <Selection.Context value={selected}>
                    {showIndicators && (
                      <Indicator.Columns
                        columns={columns}
                        rows={rows}
                        selected={selected}
                        editable={editable}
                        onSelect={handleColSelect}
                        onSelectAll={handleSelectAll}
                        onResize={handleColResize}
                        onMovePress={editable ? colMove.press : undefined}
                        shifts={colShifts}
                      />
                    )}
                    <Droppable value={droppable === true}>
                      <DragOver.Context
                        value={dragOverCell == null ? NO_CELLS : [dragOverCell]}
                      >
                        {rows.map((row, rowIndex) => (
                          <Row
                            key={row.key}
                            index={rowIndex}
                            itemKey={row.key}
                            resourceKey={key}
                            cells={row.cells}
                            columns={colSizes}
                            x={indicatorSize}
                            y={rowYs[rowIndex]}
                            size={row.size}
                            editable={editable}
                            last={rowIndex === rows.length - 1}
                            corners={corners}
                            bottomInsets={bottomInsets[rowIndex]}
                            showIndicator={showIndicators}
                            onSelect={handleRowSelect}
                            onResize={handleRowResize}
                            onCellSelect={handleCellSelect}
                            onMovePress={editable ? rowMove.press : undefined}
                            shift={rowShifts?.[rowIndex]}
                            colShifts={colShifts}
                          />
                        ))}
                      </DragOver.Context>
                    </Droppable>
                  </Selection.Context>
                </Aether.Composite>
              </tbody>
            </table>
          </Menu.ContextMenu>
          <Borders.Overlay
            strokes={drawnStrokes}
            corners={corners}
            columns={drawnCols}
            rows={drawnRows}
            inset={indicatorSize}
          />
          {selected.length > 0 && (
            <Borders.Overlay
              className={CSS.BM("table-borders", "selection")}
              strokes={Borders.outline(drawnFormats, selected)}
              corners={corners}
              columns={drawnCols}
              rows={drawnRows}
              inset={indicatorSize}
            />
          )}
          {rowMove.move != null && rowShifts != null && (
            <Move.Overlay
              direction="y"
              move={rowMove.move}
              sizes={rowSizes}
              shifts={rowShifts}
              span={totalCol}
            />
          )}
          {colMove.move != null && colShifts != null && (
            <Move.Overlay
              direction="x"
              move={colMove.move}
              sizes={colSizes}
              shifts={colShifts}
              span={totalRow}
            />
          )}
          {droppable === true && (
            <div
              className={CSS.BE("table-frame", "drop-col")}
              data-droppable
              data-drag-over={dropCol || undefined}
              style={{
                top: indicatorSize,
                left: indicatorSize + totalCol,
                width: columns.at(-1)?.size ?? BASE_COL_SIZE,
                height: totalRow > 0 ? totalRow : BASE_ROW_SIZE,
              }}
            />
          )}
          {droppable === true && (
            <div
              className={CSS.BE("table-frame", "drop-row")}
              data-droppable
              data-drag-over={dropRow || undefined}
              style={{
                top: indicatorSize + totalRow,
                left: indicatorSize,
                width: totalCol > 0 ? totalCol : BASE_COL_SIZE,
                height: rows.at(-1)?.size ?? BASE_ROW_SIZE,
              }}
            />
          )}
          {editable && (
            <>
              <AddCountControl
                className={CSS.BE("table-frame", "add-col")}
                resourceName="column"
                onAdd={(count) => addCol({ count })}
              />
              <AddCountControl
                className={CSS.BE("table-frame", "add-row")}
                resourceName="row"
                onAdd={(count) => addRow({ count })}
              />
            </>
          )}
        </div>
      </div>
    </div>
  );
};

export const getCellColumn = Indicator.getCellColumn;
