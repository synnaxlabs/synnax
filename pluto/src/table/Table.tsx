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
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, math, xy } from "@synnaxlabs/x";
import {
  type ComponentPropsWithRef,
  type ReactElement,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { AddCountControl } from "@/table/AddCountControl";
import { table as aetherTable } from "@/table/aether";
import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import type { ConfirmLosses } from "@/table/change";
import { useClipboard } from "@/table/clipboard";
import {
  BOLD_COMMAND,
  ERASE_COMMAND,
  SELECT_ALL_COMMAND,
  SELECT_VARIANT_COMMAND,
} from "@/table/commands";
import { Drop } from "@/table/drop";
import { Fill } from "@/table/fill";
import { useFit } from "@/table/fit";
import type { RowFormat } from "@/table/format";
import { Indicator } from "@/table/indicator";
import { addCols, addRows, type InsertOptions } from "@/table/insert";
import { coverageOf, findCellPosition, type RowLayout } from "@/table/layout";
import { Menu } from "@/table/menu";
import { Move } from "@/table/move";
import {
  useColumns,
  useDispatch,
  useFormats,
  useGetCurrent,
  useGridlines,
  useRedo,
  useRows,
  useSetChanged,
  useUndo,
} from "@/table/queries";
import { Row } from "@/table/Row";
import { useSelect } from "@/table/select";
import { Selection } from "@/table/selection";
import { grow, type Sized } from "@/table/sizing";
import { useKey } from "@/table/Suspended";
import { Canvas } from "@/vis/canvas";

const NONE_HIDDEN: string[] = [];

const REGULAR = 400;
const BOLD = 600;

// keysAt returns the keys of the rows or columns at the indices.
const keysAt = (items: Sized[], indices: number[]): string[] =>
  indices.map((i) => items[i].key);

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
        keys.push(cellKey);
    }),
  );
  return keys;
};

// centerOffset returns where the frame starts along one axis to center the cells. The
// indicators take no part, so the cells keep their place when they show or hide.
const centerOffset = (space: number, cells: number, indicatorSize: number): number =>
  Math.max(0, Math.floor((space - cells) / 2) - indicatorSize);

// useSizes is a hook because the compiler caches a hook's result, which keeps the rows
// from rendering on each change of the selection.
const useSizes = (items: Sized[]): number[] => items.map(({ size }) => size);

// useSized drops what the canvas does not need, such as the cells of a row.
const useSized = (items: Sized[]): Sized[] =>
  items.map(({ key, size }) => ({ key, size }));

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
  // showIndicators controls whether the row and column indicator strips render.
  // Defaults to true. Consumers typically force this to true while editable is true so
  // structural controls remain reachable, and let it follow a persistent preference
  // otherwise.
  showIndicators?: boolean;
  /**
   * Centers the cells in the container. The indicators do not move them, unless the
   * space beside the cells is too small to hold the indicators. No effect on an axis
   * the table overflows.
   */
  centered?: boolean;
  /**
   * The items of the context menu, built from the parts in `Table.Menu` and the
   * caller's own. Each part reads what the menu acts on from `Table.Menu.useContext`.
   * With no menu, a right click opens nothing.
   */
  menu?: ReactElement;
  /**
   * The caller's own `Shortcut.Handler`s. The table provides them while cells are
   * selected in edit mode, and their keys act only while it has the focus.
   */
  commands?: ReactElement;
  /**
   * Receives a cell type that a person drops in edit mode, and the cells it landed on,
   * which the table selects first. Without it, the table takes no cell type.
   */
  onChangeVariant?: (cells: string[], variant: Cell.Variant) => void;
  /**
   * Asks before a drop of channels in edit mode removes content from cells. Without it,
   * the table takes no channels.
   */
  confirmLosses?: ConfirmLosses;
}

export const Table = ({
  selected = [],
  onSelectionChange,
  editable = false,
  showIndicators = true,
  centered = false,
  menu,
  commands,
  onChangeVariant,
  confirmLosses,
  visible,
  className,
  ...rest
}: TableProps): ReactElement => {
  const key = useKey();
  const rows = useRows({ key });
  const columns = useColumns({ key });
  const { dispatch, beginTransaction } = useDispatch();
  const formats = useFormats({ key });
  const gridlines = useGridlines({ key });
  const { sizes } = Theming.use();
  const drawsGrid = gridlines === "always" || (gridlines === "editing" && editable);
  const strokes = Borders.construct(formats, {
    gridlines: drawsGrid,
    indicators: showIndicators,
  });
  const bottomInsets = Borders.bottomInsets(strokes);
  const corners = Borders.corners(strokes, {
    indicators: showIndicators,
    radius: sizes.border.radius.small * sizes.base,
  });

  const getCurrent = useGetCurrent({ key });
  const fit = useFit({ key });
  const setChanged = useSetChanged({ key });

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
  const eraseCells = (cells: string[]) => {
    if (cells.length === 0) return;
    dispatch({
      key,
      actions: [
        table.eraseCells({
          cells,
          template: Cell.defaultConfig("text"),
        }),
      ],
    });
  };
  const { undo } = useUndo({ key });
  const { redo } = useRedo({ key });

  const tableElRef = useRef<HTMLTableElement>(null);
  const indicatorSize = showIndicators ? Indicator.SIZE : 0;
  const selection = useSelect({
    rows,
    columns,
    inset: indicatorSize,
    selected,
    editable,
    ref: tableElRef,
    onChange: onSelectionChange,
  });
  const handlePaste = (overwritten: string[]) => {
    if (overwritten.length !== 0) selection.select(overwritten);
  };
  const { onCopy, onCut, onPaste, copy, cut, paste } = useClipboard({
    key,
    selected,
    onPaste: handlePaste,
    onCut: editable ? eraseCells : undefined,
    container: tableElRef,
  });

  const cellsOf = (keys: string[]): table.Cell[] => {
    const held = new Set(keys);
    const { rows = [] } = getCurrent() ?? {};
    return rows.flatMap(({ cells }) => cells.filter(({ key }) => held.has(key)));
  };
  const selectVariant = () => {
    const variants = new Set(cellsOf(selected).map(({ config }) => config.variant));
    const { rows = [] } = getCurrent() ?? {};
    selection.select(
      rows.flatMap(({ cells }) =>
        cells.flatMap((c) => (variants.has(c.config.variant) ? [c.key] : [])),
      ),
    );
  };
  // Bold text turns regular only when all of it is bold, as in a text editor.
  const toggleBold = () => {
    const texts = cellsOf(selected).flatMap(({ key, config }) =>
      config.variant === "text" ? [{ key, config }] : [],
    );
    const weight = texts.every(({ config }) => config.weight >= BOLD) ? REGULAR : BOLD;
    const actions = setChanged(
      texts.map(({ key, config }) => ({
        key,
        base: config,
        next: { ...config, weight },
      })),
    );
    if (actions.length > 0) dispatch({ key, actions });
  };

  const contextMenu = LyraMenu.useContextMenu();
  // Whether the menu opened over the table, not over the space beside it.
  const [overTable, setOverTable] = useState(false);
  const handleContextMenu = (e: React.MouseEvent<HTMLElement>) => {
    if (menu == null) return;
    const { target } = e;
    setOverTable(
      target instanceof Node && tableElRef.current?.contains(target) === true,
    );
    contextMenu.open(e);
  };
  const renderMenu = ({ target }: LyraMenu.ContextMenuMenuProps): ReactElement => {
    const pointed = target?.id ?? "";
    const at = findCellPosition(rows, pointed) == null ? [] : [pointed];
    const cells = editable ? selected : at;
    const value: Menu.ContextValue = {
      editable,
      cells: overTable ? cells : [],
      selectAll: selection.selectAll,
      selectVariant,
      cut,
      copy,
      paste,
      erase: () => eraseCells(cells),
      addRows: addRow,
      addColumns: addCol,
      removeRows: removeRow,
      removeColumns: removeCol,
    };
    return (
      <LyraMenu.Menu gap="small">
        <Menu.Context value={value}>{menu}</Menu.Context>
      </LyraMenu.Menu>
    );
  };

  const drop = Drop.use({
    rows,
    selected,
    enabled: editable,
    onSelect: selection.select,
    onDropVariant: onChangeVariant,
    confirmLosses,
  });

  const sizedRows = useSized(rows);
  const sizedColumns = useSized(columns);
  const { path, setState, subscribe, getSnapshot } = Aether.useLifecycle({
    type: aetherTable.Table.TYPE,
    schema: aetherTable.Table.stateZ,
    initialState: {
      region: box.ZERO,
      visible,
      rows: sizedRows,
      columns: sizedColumns,
    },
  });

  useEffect(() => setState((s) => ({ ...s, visible })), [visible]);
  useEffect(
    () => setState((s) => ({ ...s, rows: sizedRows, columns: sizedColumns })),
    [sizedRows, sizedColumns],
  );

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
  const rowsRef = useSyncedRef(rows);
  const columnsRef = useSyncedRef(columns);

  const { touched, whole } = coverageOf(rows, selected);
  const selectedRows = keysAt(rows, whole.rows);
  const selectedCols = keysAt(columns, whole.columns);

  // A move selects what it moved. Cell keys travel with their row or column, so the
  // keys read before the dispatch name the cells at their new position.
  const finishMove = (cells: string[], actions: table.Action[]): void => {
    if (actions.length > 0) dispatch({ key, actions });
    selection.select(cells);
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
  const fill = Fill.use({
    rows,
    columns,
    inset: indicatorSize,
    selected,
    enabled: editable,
    ref: tableElRef,
    onSelect: selection.select,
  });
  // A method call would make the whole move object, new on each render, a dependency.
  const consumeRowMoved = rowMove.consumeMoved;
  const consumeColMoved = colMove.consumeMoved;

  const rowSizes = useSizes(rows);
  const totalRow = math.sum(rowSizes);
  const colSizes = useSizes(columns);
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
  // An object shared with the lines above would render every row again.
  const drawnStrokes = Borders.construct(drawnFormats, {
    gridlines: drawsGrid,
    indicators: showIndicators,
  });
  // The canvas does not slide, so value cells a move displaces draw nothing until it
  // ends.
  const hidden = displacedCells(rows, rowShifts, colShifts);
  useEffect(() => setState((s) => ({ ...s, hidden })), [hidden]);

  const filling = fill.extent?.count === 0 ? null : fill.extent;
  const previewing = filling != null || drop.hover != null;

  const tableHasFocus = (): boolean =>
    tableElRef.current?.contains(document.activeElement) === true;

  const handleRowSelect = (index: number, e: React.MouseEvent) => {
    if (!consumeRowMoved()) selection.selectRow(index, e);
  };

  const handleColSelect = (index: number, e: React.MouseEvent) => {
    if (!consumeColMoved()) selection.selectColumn(index, e);
  };

  // The transaction only shows the sizes. A release sends the last ones as one undo
  // step, and a cancel leaves no step.
  const startResize = (actionsOf: (by: number) => table.Action[]): Indicator.Resize => {
    const tx = beginTransaction({ key });
    let last: table.Action[] = [];
    return {
      show: (by) => {
        last = actionsOf(by);
        tx.add(last);
      },
      commit: () => {
        tx.abort();
        if (last.length > 0) dispatch({ key, actions: last });
      },
      cancel: tx.abort,
    };
  };

  // A drag on the edge of one of several selected rows or columns resizes all of them.
  // Both read the table at the press, so a new selection makes no new handlers.
  const handleRowResizeStart = (rowKey: string) => {
    const start = rowsRef.current;
    const { whole } = coverageOf(start, selectedRef.current);
    const selected = keysAt(start, whole.rows);
    const group = selected.includes(rowKey) ? selected : [rowKey];
    const sizes = start.filter(({ key }) => group.includes(key));
    return startResize((by) => grow(sizes, by).map(table.resizeRow));
  };

  // An edge of a selected column acts on every selected column.
  const colsOfEdge = (colKey: string): string[] => {
    const { whole } = coverageOf(rowsRef.current, selectedRef.current);
    const selected = keysAt(columnsRef.current, whole.columns);
    return selected.includes(colKey) ? selected : [colKey];
  };
  const handleColResizeStart = (colKey: string) => {
    const group = colsOfEdge(colKey);
    const sizes = columnsRef.current.filter(({ key }) => group.includes(key));
    return startResize((by) => grow(sizes, by).map(table.resizeCol));
  };

  const handleColFit = (colKey: string): void => fit(colsOfEdge(colKey));

  const tableStyle = { width: totalCol, height: totalRow };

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
    if (selected.length > 0) selection.select([]);
  };
  const offset = centered ? (held ?? liveOffset) : xy.ZERO;
  const { x: offsetX, y: offsetY } = offset;
  // The canvas moves the whole table, so a new offset renders no cell again.
  useLayoutEffect(
    () =>
      setState((s) => ({
        ...s,
        offset: { x: offsetX + indicatorSize, y: offsetY + indicatorSize },
      })),
    [offsetX, offsetY, indicatorSize],
  );
  const frameStyle =
    offset.x === 0 && offset.y === 0
      ? undefined
      : { transform: `translate(${offset.x}px, ${offset.y}px)` };

  return (
    <div
      className={CSS.cls(CSS.B("table-surface"), className)}
      onContextMenu={handleContextMenu}
      {...rest}
    >
      <div ref={canvasRef} className={CSS.BE("table-surface", "canvas")} />
      {editable && (
        <>
          <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undo} />
          <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={redo} />
          <Shortcut.Handler command={SELECT_ALL_COMMAND} onRun={selection.selectAll} />
          {/* These keys act only from the table, so Delete elsewhere in the tab cannot
          wipe cells. */}
          {selected.length > 0 && (
            <Shortcut.Area active keysActive={tableHasFocus}>
              <Shortcut.Handler
                command={ERASE_COMMAND}
                onRun={() => eraseCells(selected)}
              />
              <Shortcut.Handler command={BOLD_COMMAND} onRun={toggleBold} />
              <Shortcut.Handler
                command={SELECT_VARIANT_COMMAND}
                onRun={selectVariant}
              />
              {commands}
            </Shortcut.Area>
          )}
        </>
      )}
      <div
        className={CSS.BE("table-surface", "scroll")}
        onScroll={handleScroll}
        onPointerDownCapture={handlePress}
        onClick={handleBlankClick}
        {...drop.handlers}
      >
        <div
          className={CSS.cls(
            CSS.B("table-frame"),
            CSS.editable(editable),
            (rowShifts != null || colShifts != null) && CSS.BM("table-frame", "moving"),
            previewing && CSS.BM("table-frame", "previewing"),
          )}
          style={frameStyle}
          onPointerDown={handlePointerDown}
          onClick={handleBlankClick}
        >
          <LyraMenu.ContextMenu menu={renderMenu} {...contextMenu}>
            <table
              ref={tableElRef}
              className={CSS.cls(CSS.B("table"), contextMenu.className)}
              style={tableStyle}
              onCopy={onCopy}
              onCut={onCut}
              onPaste={editable ? onPaste : undefined}
              onClick={selection.onClick}
              onContextMenu={selection.onClick}
              onPointerDown={selection.onPointerDown}
              onKeyDown={selection.onKeyDown}
              tabIndex={-1}
            >
              <tbody>
                <Aether.Composite path={path}>
                  <Cell.Editable value={editable}>
                    <Selection.Context value={selected}>
                      {showIndicators && (
                        <Indicator.Columns
                          columns={columns}
                          selected={touched.columns}
                          allSelected={
                            rows.length > 0 && whole.rows.length === rows.length
                          }
                          editable={editable}
                          onSelect={handleColSelect}
                          onSelectAll={selection.selectAll}
                          onResizeStart={handleColResizeStart}
                          onFit={handleColFit}
                          onMovePress={editable ? colMove.press : undefined}
                          shifts={colShifts}
                        />
                      )}
                      {rows.map((row, rowIndex) => (
                        <Row
                          key={row.key}
                          index={rowIndex}
                          itemKey={row.key}
                          resourceKey={key}
                          cells={row.cells}
                          columns={columns}
                          size={row.size}
                          selected={touched.rows.includes(rowIndex)}
                          editable={editable}
                          last={rowIndex === rows.length - 1}
                          corners={corners}
                          bottomInsets={bottomInsets[rowIndex]}
                          showIndicator={showIndicators}
                          onSelect={handleRowSelect}
                          onResizeStart={handleRowResizeStart}
                          onMovePress={editable ? rowMove.press : undefined}
                          shift={rowShifts?.[rowIndex]}
                          colShifts={colShifts}
                        />
                      ))}
                    </Selection.Context>
                  </Cell.Editable>
                </Aether.Composite>
              </tbody>
            </table>
          </LyraMenu.ContextMenu>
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
          {fill.block != null && movedRows == null && movedCols == null && (
            <Fill.Handle
              block={fill.block}
              rowSizes={rowSizes}
              colSizes={colSizes}
              inset={indicatorSize}
              onPointerDown={fill.press}
            />
          )}
          {drop.droppable && (
            <Drop.Overlay
              rows={rows}
              targets={drop.targets}
              rowSizes={rowSizes}
              colSizes={colSizes}
              corners={corners}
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
        {filling != null && (
          <Fill.Preview
            extent={filling}
            selected={selected}
            origin={xy.translate(offset, { x: indicatorSize, y: indicatorSize })}
          />
        )}
        {drop.hover != null && (
          <Drop.Preview
            {...drop.hover}
            selected={selected}
            origin={xy.translate(offset, { x: indicatorSize, y: indicatorSize })}
          />
        )}
      </div>
    </div>
  );
};

export const getCellColumn = Indicator.getCellColumn;
