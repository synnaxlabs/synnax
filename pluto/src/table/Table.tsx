// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { xy } from "@synnaxlabs/x";
import {
  type ComponentPropsWithRef,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { AddCountControl } from "@/table/AddCountControl";
import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import type { ConfirmLosses } from "@/table/change";
import { useClipboard } from "@/table/clipboard";
import {
  BOLD_COMMAND,
  CLEAR_SELECTION_COMMAND,
  EDIT_TEXT_COMMAND,
  ERASE_COMMAND,
  SELECT_ALL_COMMAND,
  SELECT_VARIANT_COMMAND,
} from "@/table/commands";
import { SCROLL_CLASS } from "@/table/drag";
import { Drop } from "@/table/drop";
import { useCanEditText, useEdits } from "@/table/edits";
import { Fill } from "@/table/fill";
import type { RowFormat } from "@/table/format";
import { HoverReason } from "@/table/HoverReason";
import { Indicator } from "@/table/indicator";
import { coverageOf, findCellPosition, type RowLayout } from "@/table/layout";
import { Menu } from "@/table/menu";
import { Move } from "@/table/move";
import {
  useColumns,
  useFormats,
  useGridlines,
  useKept,
  useRedo,
  useRows,
  useUndo,
} from "@/table/queries";
import { useResize } from "@/table/resize";
import { Row } from "@/table/Row";
import { cellAt, useSelect } from "@/table/select";
import { Selection } from "@/table/selection";
import { transform } from "@/table/shift";
import { type Sized, type Sizes, sizesOf, totalOf } from "@/table/sizing";
import { useSurface, type UseSurfaceProps } from "@/table/surface";
import { isWhole, type Lane, useLanes } from "@/table/window";

// useSizes is a hook because the compiler caches a hook's result, which keeps the rows
// from rendering on each change of the selection.
const useSizes = (rows: Sized[], columns: Sized[]): Sizes => sizesOf({ rows, columns });

const shownLane = ({ size }: Sized, index: number): Lane => ({
  kind: "shown",
  index,
  size,
});

// Finds the rows and columns of elements of the table by their DOM ids.
const usePinned = (
  rows: RowLayout[],
  columns: Sized[],
  ...ids: (string | null)[]
): Partial<xy.XY>[] =>
  ids.flatMap((id): Partial<xy.XY>[] => {
    if (id == null) return [];
    const x = columns.findIndex(({ key }) => Indicator.idOf("x", key) === id);
    if (x !== -1) return [{ x }];
    const y = rows.findIndex(({ key }) => Indicator.idOf("y", key) === id);
    if (y !== -1) return [{ y }];
    const cell = findCellPosition(rows, id);
    return cell == null ? [] : [cell];
  });

const useKeptByRow = (kept: xy.XY[]): Map<number, Set<number>> => {
  const byRow = new Map<number, Set<number>>();
  for (const { x, y } of kept) {
    const row = byRow.get(y) ?? new Set();
    byRow.set(y, row.add(x));
  }
  return byRow;
};

const INDICATOR_WIDTH = { width: Indicator.SIZE };

const widthOf = ({ size }: Lane): { width: number } => ({ width: size });

interface EditTextHandlerProps extends Pick<Shortcut.HandlerProps, "onRun"> {
  selected: string[];
}

// Apart from the table, so a change of a config does not render the table.
const EditTextHandler = ({
  selected,
  onRun,
}: EditTextHandlerProps): ReactElement | null => {
  if (!useCanEditText(selected)) return null;
  return <Shortcut.Handler command={EDIT_TEXT_COMMAND} onRun={onRun} />;
};

export interface TableProps
  extends
    Omit<ComponentPropsWithRef<"div">, "onCopy" | "onPaste" | "onContextMenu">,
    Pick<UseSurfaceProps, "visible" | "onFreeSpaceChange"> {
  /** The keys of the selected cells. The caller owns the selection. */
  selected?: string[];
  /** Receives the cells that a person selects, for the caller to store. */
  onSelectionChange?: (next: string[]) => void;
  /** Whether a person can select and change cells, rows, and columns. */
  editable?: boolean;
  /**
   * Whether the strips with the letters and the numbers show. They hold the controls
   * that size and move rows and columns, so keep them while the table is editable.
   */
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
  selected: given = [],
  onSelectionChange,
  editable = false,
  showIndicators = true,
  centered = false,
  menu,
  commands,
  onChangeVariant,
  confirmLosses,
  visible,
  onFreeSpaceChange,
  className,
  ...rest
}: TableProps): ReactElement => {
  const rows = useRows();
  const columns = useColumns();
  const formats = useFormats();
  const gridlines = useGridlines();
  const { base, border } = Theming.use().sizes;
  const { undo } = useUndo();
  const { redo } = useRedo();
  const inset = showIndicators ? Indicator.SIZE : 0;
  const sizes = useSizes(rows, columns);
  const total = totalOf(sizes);
  // The caller can still hold cells that are gone. An undo brings them back selected,
  // unless the person clears the selection first.
  const present = new Set(rows.flatMap(({ cells }) => cells));
  const selected = given.filter((key) => present.has(key));
  const { touched, whole } = coverageOf(rows, selected);

  const tableElRef = useRef<HTMLTableElement>(null);
  const selection = useSelect({
    rows,
    columns,
    inset,
    selected,
    editable,
    ref: tableElRef,
    onChange: onSelectionChange,
  });
  // Apart, so what only adds rows and columns does not render on a selection.
  const { insert, remove, erase, selectVariant, toggleBold } = useEdits({
    selected,
    onSelect: selection.select,
  });
  const resize = useResize({ rows, columns, selected });
  const moves = Move.use({
    rows,
    columns,
    selected: whole,
    ref: tableElRef,
    onSelect: selection.select,
  });
  const { move: movedRows } = moves.rows;
  const { move: movedColumns } = moves.columns;
  const isMoving = movedRows != null || movedColumns != null;
  const fill = Fill.use({
    rows,
    columns,
    inset,
    selected,
    enabled: editable,
    ref: tableElRef,
    onSelect: selection.select,
  });
  const drop = Drop.use({
    rows,
    selected,
    enabled: editable,
    onSelect: selection.select,
    onDropVariant: onChangeVariant,
    confirmLosses,
  });
  const { onCopy, onCut, onPaste, copy, cut, paste } = useClipboard({
    selected,
    onPaste: (overwritten) => {
      if (overwritten.length > 0) selection.select(overwritten);
    },
    onCut: editable ? erase : undefined,
    container: tableElRef,
  });

  // Each call needs options of its own. The compiler ties calls that share an object to
  // each other, and every row would render again for each new selection.
  const strokesOf = (rows: RowFormat[]): Borders.Strokes =>
    Borders.construct(rows, {
      gridlines: gridlines === "always" || (gridlines === "editing" && editable),
      indicators: showIndicators,
    });
  const strokes = strokesOf(formats);
  const bottomInsets = Borders.bottomInsets(strokes);
  const corners = Borders.corners(strokes, {
    indicators: showIndicators,
    radius: border.radius.small * base,
  });
  // The lines take the order that a move previews, as its cells do.
  const drawnSizes = {
    x: Move.arrange(sizes.x, movedColumns),
    y: Move.arrange(sizes.y, movedRows),
  };
  const drawnFormats = isMoving
    ? Move.arrange(formats, movedRows).map((row) => ({
        ...row,
        cells: Move.arrange(row.cells, movedColumns),
      }))
    : formats;
  const drawnStrokes = isMoving ? strokesOf(drawnFormats) : strokes;

  // The canvas does not slide, so what the cells that a move displaces draw on it hides
  // until the move ends.
  const hidden = Move.displaced(rows, movedRows?.shifts, movedColumns?.shifts);
  const { path, canvasRef, offset, zone, onScroll, onPointerDown } = useSurface({
    visible,
    rows,
    columns,
    hidden,
    centered,
    size: total,
    inset,
    onFreeSpaceChange,
  });
  const origin = xy.translate(offset, { x: inset, y: inset });
  // The cell that holds the focus stays on the page, so a scroll never ends an edit. A
  // lone selected cell stays too, for the keys that edit it.
  const isWindowed = !isWhole(rows);
  const [focused, setFocused] = useState<string | null>(null);
  const handleFocus = ({ target }: React.FocusEvent) =>
    setFocused(cellAt(rows, target));
  // A table that grows can have an open edit from before.
  useLayoutEffect(() => {
    if (isWindowed) setFocused(cellAt(rows, document.activeElement));
  }, [isWindowed]);
  const lone = isWindowed && selected.length === 1 ? selected[0] : null;
  // The element that the pointer pressed last stays, as a drag ends when it goes.
  const [held, setHeld] = useState<string | null>(null);
  const handleHold = ({ target }: React.PointerEvent) =>
    setHeld(target instanceof Element ? (target.closest("td")?.id ?? null) : null);
  const pinned = usePinned(rows, columns, focused, lone, held);
  const kept = useKept({ editable });
  const keptByRow = useKeptByRow(kept);
  const lanes = useLanes({
    rows,
    sizes,
    zone,
    rowShifts: movedRows?.shifts,
    columnShifts: movedColumns?.shifts,
    pinned,
    kept,
  });
  const frameStyle = { transform: transform(offset) };

  const filling = fill.extent?.count === 0 ? null : fill.extent;
  const previewing = filling != null || drop.hover != null;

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
      editText,
      cut,
      copy,
      paste,
      erase: () => erase(cells),
      insert,
      remove,
    };
    return (
      <LyraMenu.Menu gap="small">
        <Menu.Context value={value}>{menu}</Menu.Context>
      </LyraMenu.Menu>
    );
  };

  const tableHasFocus = (): boolean =>
    tableElRef.current?.contains(document.activeElement) === true;
  const editText = (): void => Text.edit(Cell.textID(selected[0]), tableElRef.current);

  // A method call would make the whole move object, new on each render, a dependency.
  const { consumeMoved: consumeRowMoved } = moves.rows;
  const { consumeMoved: consumeColMoved } = moves.columns;
  const handleRowSelect = (index: number, e: React.MouseEvent) => {
    if (!consumeRowMoved()) selection.selectRow(index, e);
  };
  const handleColSelect = (index: number, e: React.MouseEvent) => {
    if (!consumeColMoved()) selection.selectColumn(index, e);
  };

  // A drag that ends on the blank space also clicks it, so a click counts only when its
  // press was there too.
  const pressedRef = useRef<EventTarget | null>(null);
  const handlePress = ({ target }: React.PointerEvent) => {
    pressedRef.current = target;
  };
  const handleBlankClick = ({ target, currentTarget }: React.MouseEvent) => {
    if (!editable || target !== currentTarget || target !== pressedRef.current) return;
    if (given.length > 0) selection.select([]);
  };

  return (
    <div
      className={CSS.cls(CSS.B("table-surface"), className)}
      onContextMenu={handleContextMenu}
      {...rest}
    >
      <div ref={canvasRef} className={CSS.BE("table-surface", "canvas")} />
      {!editable && <HoverReason tableRef={tableElRef} />}
      {editable && (
        <>
          <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undo} />
          <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={redo} />
          <Shortcut.Handler command={SELECT_ALL_COMMAND} onRun={selection.selectAll} />
          {given.length > 0 && (
            <Shortcut.Handler
              command={CLEAR_SELECTION_COMMAND}
              onRun={() => selection.select([])}
            />
          )}
          {/* These keys act only from the table, so Delete elsewhere in the tab cannot
          wipe cells. */}
          {selected.length > 0 && (
            <Shortcut.Area active keysActive={tableHasFocus}>
              <Shortcut.Handler command={ERASE_COMMAND} onRun={() => erase(selected)} />
              <EditTextHandler selected={selected} onRun={editText} />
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
        className={SCROLL_CLASS}
        onScroll={onScroll}
        onPointerDownCapture={handlePress}
        onClick={handleBlankClick}
        {...drop.handlers}
      >
        <div
          className={CSS.cls(
            CSS.B("table-frame"),
            CSS.editable(editable),
            isMoving && CSS.BM("table-frame", "moving"),
            previewing && CSS.BM("table-frame", "previewing"),
          )}
          style={frameStyle}
          onPointerDown={onPointerDown}
          onClick={handleBlankClick}
        >
          <LyraMenu.ContextMenu menu={renderMenu} {...contextMenu}>
            <table
              ref={tableElRef}
              className={CSS.cls(CSS.B("table"), contextMenu.className)}
              style={total}
              onCopy={onCopy}
              onCut={onCut}
              onPaste={editable ? onPaste : undefined}
              onClick={selection.onClick}
              onContextMenu={selection.onClick}
              onPointerDownCapture={isWindowed ? handleHold : undefined}
              onPointerDown={selection.onPointerDown}
              onKeyDownCapture={selection.onKeyDownCapture}
              onFocus={isWindowed ? handleFocus : undefined}
              tabIndex={-1}
              aria-rowcount={
                lanes == null ? undefined : rows.length + (showIndicators ? 1 : 0)
              }
              aria-colcount={
                lanes == null ? undefined : columns.length + (showIndicators ? 1 : 0)
              }
            >
              {lanes != null && (
                <colgroup>
                  {showIndicators && <col style={INDICATOR_WIDTH} />}
                  {lanes.x.map((lane, i) => (
                    <col key={i} style={widthOf(lane)} />
                  ))}
                </colgroup>
              )}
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
                          onResizeStart={resize.startColumn}
                          onFit={resize.fitColumn}
                          onMovePress={editable ? moves.columns.press : undefined}
                          shifts={movedColumns?.shifts}
                          lanes={lanes?.x}
                        />
                      )}
                      {(lanes?.y ?? rows.map(shownLane)).map((lane, at) => {
                        const { kind, index: rowIndex } = lane;
                        if (kind === "gap")
                          return (
                            <tr key={`gap-${at}`} style={{ height: lane.size }}>
                              <Indicator.Gap />
                            </tr>
                          );
                        const row = rows[rowIndex];
                        return (
                          <Row
                            key={row.key}
                            index={rowIndex}
                            itemKey={row.key}
                            columns={columns}
                            size={row.size}
                            selected={touched.rows.includes(rowIndex)}
                            editable={editable}
                            last={rowIndex === rows.length - 1}
                            corners={corners}
                            bottomInsets={bottomInsets[rowIndex]}
                            showIndicator={showIndicators}
                            onSelect={handleRowSelect}
                            onResizeStart={resize.startRow}
                            onMovePress={editable ? moves.rows.press : undefined}
                            shift={movedRows?.shifts[rowIndex]}
                            colShifts={movedColumns?.shifts}
                            lanes={lanes?.x}
                            isKept={kind === "kept"}
                            kept={keptByRow.get(rowIndex)}
                          />
                        );
                      })}
                    </Selection.Context>
                  </Cell.Editable>
                </Aether.Composite>
              </tbody>
            </table>
          </LyraMenu.ContextMenu>
          <Borders.Overlay
            strokes={drawnStrokes}
            corners={corners}
            sizes={drawnSizes}
            inset={inset}
            zone={lanes == null ? undefined : zone}
          />
          {selected.length > 0 && (
            <Borders.Overlay
              className={CSS.BM("table-borders", "selection")}
              strokes={Borders.outline(drawnFormats, selected)}
              corners={corners}
              sizes={drawnSizes}
              inset={inset}
              zone={lanes == null ? undefined : zone}
            />
          )}
          {fill.block != null && !isMoving && (
            <Fill.Handle
              block={fill.block}
              sizes={sizes}
              inset={inset}
              onPointerDown={fill.press}
            />
          )}
          {drop.droppable && (
            <Drop.Overlay
              rows={rows}
              targets={drop.targets}
              sizes={sizes}
              corners={corners}
              inset={inset}
            />
          )}
          {movedRows != null && (
            <Move.Overlay
              direction="y"
              move={movedRows}
              sizes={sizes.y}
              span={total.width}
            />
          )}
          {movedColumns != null && (
            <Move.Overlay
              direction="x"
              move={movedColumns}
              sizes={sizes.x}
              span={total.height}
            />
          )}
          {editable && (
            <>
              <AddCountControl
                className={CSS.BE("table-frame", "add-col")}
                resourceName="column"
                onAdd={(count) => insert("x", { count })}
              />
              <AddCountControl
                className={CSS.BE("table-frame", "add-row")}
                resourceName="row"
                onAdd={(count) => insert("y", { count })}
              />
            </>
          )}
        </div>
        {filling != null && (
          <Fill.Preview extent={filling} selected={selected} origin={origin} />
        )}
        {drop.hover != null && (
          <Drop.Preview {...drop.hover} selected={selected} origin={origin} />
        )}
      </div>
    </div>
  );
};

export const getCellColumn = Indicator.getCellColumn;
