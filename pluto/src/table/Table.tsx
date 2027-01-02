// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { useCombinedRefs } from "@synnaxlabs/lyra/hooks";
import { compareDeps, useMemoEach } from "@synnaxlabs/lyra/memo";
import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep, type xy } from "@synnaxlabs/x";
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
import type { ChooseList, ConfirmLosses } from "@/table/change";
import { useClipboard } from "@/table/clipboard";
import {
  BOLD_COMMAND,
  CLEAR_SELECTION_COMMAND,
  EDIT_TEXT_COMMAND,
  ERASE_COMMAND,
  SELECT_ALL_COMMAND,
  SELECT_VARIANT_COMMAND,
} from "@/table/commands";
import { CopyReads } from "@/table/CopyReads";
import { useRedo, useUndo } from "@/table/dispatch";
import { SCROLL_CLASS } from "@/table/drag";
import { useDrawn } from "@/table/drawn";
import { Drop } from "@/table/drop";
import { useCanEditText, useEdits } from "@/table/edits";
import { Fill } from "@/table/fill";
import { useFreeze } from "@/table/freeze";
import { Frozen } from "@/table/frozen";
import { HoverReason } from "@/table/HoverReason";
import { Indicator } from "@/table/indicator";
import { coverageOf, findCellPosition, type RowLayout } from "@/table/layout";
import { Menu } from "@/table/menu";
import { Merge } from "@/table/merge";
import { Move } from "@/table/move";
import {
  useColumns,
  useCopySources,
  useFormats,
  useGridlines,
  useKept,
  useRead,
  useRows,
} from "@/table/queries";
import { useResize } from "@/table/resize";
import { Row } from "@/table/Row";
import { cellAt, useSelect } from "@/table/select";
import { Selection } from "@/table/selection";
import { type Sized, type Sizes, totalOf } from "@/table/sizing";
import { useSurface, type UseSurfaceProps, useSyncShown } from "@/table/surface";
import { useTexts } from "@/table/texts";
import { Watch } from "@/table/Watch";
import { useLate } from "@/table/waves";
import { isWhole, type Lane, useLanes } from "@/table/window";

// These are hooks because the compiler caches a hook's result. Each axis keeps its own,
// so a row that changes size renders no other row.
const useSizesOf = (items: Sized[]): number[] => items.map(({ size }) => size);
const useSizes = (rows: Sized[], columns: Sized[]): Sizes => {
  const x = useSizesOf(columns);
  const y = useSizesOf(rows);
  return { x, y };
};
const useKeysOf = (items: Sized[]): string[] => items.map(({ key }) => key);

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

interface KeptRow {
  y: number;
  columns: ReadonlySet<number>;
}

// A row keeps its set until the columns in it change, so it does not render for the
// kept cells of another.
const useKeptByRow = (kept: xy.XY[]): Map<number, ReadonlySet<number>> => {
  const groups = [...Map.groupBy(kept, ({ y }) => y)].map(([y, cells]) => ({
    y,
    columns: cells.map(({ x }) => x),
  }));
  const rows = useMemoEach(
    groups,
    ({ y }) => y.toString(),
    (prev, next) => compareDeps(prev.columns, next.columns),
    ({ y, columns }): KeptRow => ({ y, columns: new Set(columns) }),
  );
  return new Map(rows.map(({ y, columns }) => [y, columns]));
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

const presentIn = (rows: RowLayout[], keys: string[]): string[] => {
  if (keys.length === 0) return keys;
  const present = new Set(rows.flatMap(({ cells }) => cells));
  return keys.filter((key) => present.has(key));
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
   * Asks before a drop or a paste of channels in edit mode removes content from cells.
   * Without it, the table takes no dropped channels.
   */
  confirmLosses?: ConfirmLosses;
  /**
   * Asks whether a pasted list of channel names goes in as channels or as text. Without
   * it, the names go in as text.
   */
  chooseList?: ChooseList;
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
  chooseList,
  visible,
  onFreeSpaceChange,
  className,
  ref,
  ...rest
}: TableProps): ReactElement => {
  const rows = useRows();
  const columns = useColumns();
  const formats = useFormats();
  const merges = Merge.use();
  const getCurrent = useRead();
  const gridlines = useGridlines();
  const { base, border } = Theming.use().sizes;
  const { undo } = useUndo();
  const { redo } = useRedo();
  const inset = showIndicators ? Indicator.SIZE : 0;
  const sizes = useSizes(rows, columns);
  const columnKeys = useKeysOf(columns);
  const total = totalOf(sizes);
  const {
    path,
    containerRef,
    scrollRef,
    view,
    offset,
    scroll,
    scrolled,
    send,
    requestTexts,
    zone,
    onScroll,
    onPointerDown,
  } = useSurface({
    visible,
    rows,
    columns,
    centered,
    size: total,
    inset,
    onFreeSpaceChange,
  });
  const combinedRef = useCombinedRefs(ref, containerRef);
  const { count: frozenCount } = useFreeze();
  const frozen = Frozen.use({ sizes, count: frozenCount, view, inset });
  // The caller can still hold cells that are gone. An undo brings them back selected,
  // unless the person clears the selection first.
  const selected = presentIn(rows, given);
  const { touched, whole } = coverageOf(rows, selected);

  const tableElRef = useRef<HTMLTableElement>(null);
  const selection = useSelect({
    rows,
    merges,
    columns,
    inset,
    frozen,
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
    frozen: frozen.size,
    onSelect: selection.select,
  });
  const { move: movedRows } = moves.rows;
  const { move: movedColumns } = moves.columns;
  const isMoving = movedRows != null || movedColumns != null;
  const fill = Fill.use({
    rows,
    columns,
    inset,
    frozen: frozen.size,
    selected,
    enabled: editable,
    ref: tableElRef,
    onSelect: selection.select,
  });
  const drop = Drop.use({
    rows,
    merges,
    selected,
    enabled: editable,
    onSelect: selection.select,
    onDropVariant: onChangeVariant,
    confirmLosses,
  });
  const isWindowed = !isWhole(rows);
  const { drawn: drawnValues, reads } = useCopySources({ selected });
  const { publish, textOf, receiveReads } = useTexts({
    drawn: drawnValues,
    reads,
    visible,
    request: requestTexts,
  });
  const { onCopy, onCut, onPaste, copy, cut, paste } = useClipboard({
    selected,
    textOf,
    confirmLosses,
    chooseList,
    onPaste: (overwritten) => {
      // Read after the paste, which can split a merged cell.
      const current = getCurrent();
      if (overwritten.length > 0 && current != null)
        selection.select(Merge.allOf(Merge.mergesOf(current), overwritten));
    },
    onCut: editable ? erase : undefined,
    container: tableElRef,
  });

  const drawn = useDrawn({
    sizes,
    formats,
    columns: columnKeys,
    merges,
    frozen,
    count: frozenCount,
    view,
    inset,
    scrolled,
    scroll,
    offset,
    gridlines: gridlines === "always" || (gridlines === "editing" && editable),
    indicators: showIndicators,
    radius: border.radius.small * base,
    movedRows,
    movedColumns,
  });
  const { corners, lefts, tops, covered } = drawn;
  // Each part shows the selection, and only a frozen one ends it at its edge.
  const outline = Borders.outline(drawn.formats, selected);
  const isCovering = covered.x != null || covered.y != null;
  const frozenOutline = isCovering
    ? Borders.outline(drawn.formats, selected, covered)
    : outline;
  // The canvas does not slide, so what the cells that a move displaces draw on it hides
  // until the move ends.
  const hidden = Move.displaced(rows, merges, movedRows?.shifts, movedColumns?.shifts);
  // The cell that holds the focus stays on the page, so a scroll never ends an edit. A
  // lone selected cell stays too, for the keys that edit it.
  const [focused, setFocused] = useState<string | null>(null);
  const handleFocus = ({ target }: React.FocusEvent) =>
    setFocused(cellAt(rows, target));
  // A table that grows can have an open edit from before.
  useLayoutEffect(() => {
    if (isWindowed) setFocused(cellAt(rows, document.activeElement));
  }, [isWindowed]);
  const shownSelected = isWindowed ? Merge.shownOf(merges, selected) : [];
  const lone = shownSelected.length === 1 ? shownSelected[0] : null;
  // The element that the pointer pressed last stays, as a drag ends when it goes.
  const [held, setHeld] = useState<string | null>(null);
  const handleHold = ({ target }: React.PointerEvent) =>
    setHeld(target instanceof Element ? (target.closest("td")?.id ?? null) : null);
  const pinned = usePinned(rows, columns, focused, lone, held);
  // The content of a merged cell is in its first cell, which can be out of view.
  const moved = movedRows ?? movedColumns;
  const holders = Merge.holdersIn(
    zone,
    { merges, sizes, frozen },
    moved == null
      ? undefined
      : { merges: moved.merges ?? merges, sizes: drawn.sizes, frozen: drawn.frozen },
  );
  const kept = [...useKept(), ...holders];
  const keptByRow = useKeptByRow(kept);
  const lanes = useLanes({
    rows,
    sizes,
    zone,
    rowShifts: movedRows?.shifts,
    columnShifts: movedColumns?.shifts,
    pinned,
    lefts,
    tops,
    kept,
  });
  const late = useLate({
    rows,
    lanes,
    zone,
    isMeasured: view.width > 0,
    lefts,
    tops,
    kept: keptByRow,
    pinned,
  });
  useSyncShown({ send, hidden, frozen: drawn.frozen.size });
  const previewAt = { offset, inset, frozen, scroll };
  // Not a transform, which a sticky element does not count.
  const frameStyle = { marginLeft: offset.x, marginTop: offset.y };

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
  const editText = (): void => {
    const [cell] = Merge.shownOf(merges, selected);
    Text.edit(Cell.textID(cell), tableElRef.current);
  };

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
      ref={combinedRef}
      className={CSS.cls(CSS.B("table-surface"), className)}
      onContextMenu={handleContextMenu}
      {...rest}
    >
      {visible && <CopyReads reads={reads} receiveReads={receiveReads} />}
      {isWindowed && <Watch />}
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
        ref={scrollRef}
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
              className={CSS.cls(
                CSS.B("table"),
                scrolled.x && CSS.BM("table", "scrolled-x"),
                scrolled.y && CSS.BM("table", "scrolled-y"),
                contextMenu.className,
              )}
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
                    <Cell.ShownText value={publish}>
                      <Cell.Watched value={isWindowed}>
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
                              lefts={lefts}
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
                                bottomInsetOf={drawn.bottomInsetOf}
                                showIndicator={showIndicators}
                                onSelect={handleRowSelect}
                                onResizeStart={resize.startRow}
                                onMovePress={editable ? moves.rows.press : undefined}
                                shift={movedRows?.shifts[rowIndex]}
                                colShifts={movedColumns?.shifts}
                                top={tops?.[rowIndex]}
                                lefts={lefts}
                                lanes={lanes?.x}
                                late={late.get(rowIndex)}
                                isKept={kind === "kept"}
                                kept={keptByRow.get(rowIndex)}
                                merged={drawn.merged[rowIndex]}
                              />
                            );
                          })}
                        </Selection.Context>
                      </Cell.Watched>
                    </Cell.ShownText>
                  </Cell.Editable>
                </Aether.Composite>
              </tbody>
            </table>
          </LyraMenu.ContextMenu>
          {Frozen.partsOf(drawn.frozen).map((stays) => (
            <Frozen.Part
              key={`${stays.x}-${stays.y}`}
              stays={stays}
              frozen={drawn.frozen}
              total={total}
              inset={inset}
              over={
                fill.block != null &&
                !isMoving &&
                deep.equal(Frozen.staysOf(drawn.frozen, fill.block.end), stays) && (
                  <Fill.Handle
                    block={fill.block}
                    sizes={sizes}
                    onPointerDown={fill.press}
                  />
                )
              }
            >
              <Borders.Overlay
                strokes={drawn.strokes}
                corners={corners}
                sizes={drawn.sizes}
                frozen={drawn.frozen.count}
                zone={
                  lanes == null ? undefined : Frozen.zoneOf(drawn.frozen, stays, zone)
                }
              />
              {selected.length > 0 && (
                <Borders.Overlay
                  className={CSS.BM("table-borders", "selection")}
                  strokes={stays.x || stays.y ? frozenOutline : outline}
                  corners={corners}
                  sizes={drawn.sizes}
                  frozen={drawn.frozen.count}
                  zone={
                    lanes == null ? undefined : Frozen.zoneOf(drawn.frozen, stays, zone)
                  }
                />
              )}
              {drop.droppable && (
                <Drop.Overlay
                  rows={rows}
                  targets={drop.targets}
                  sizes={sizes}
                  corners={corners}
                />
              )}
            </Frozen.Part>
          ))}
          {movedRows != null && (
            <Move.Overlay
              direction="y"
              move={movedRows}
              sizes={sizes.y}
              span={total.width}
              places={tops}
            />
          )}
          {movedColumns != null && (
            <Move.Overlay
              direction="x"
              move={movedColumns}
              sizes={sizes.x}
              span={total.height}
              places={lefts}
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
          <Fill.Preview extent={filling} selected={selected} at={previewAt} />
        )}
        {drop.hover != null && (
          <Drop.Preview {...drop.hover} selected={selected} at={previewAt} />
        )}
      </div>
    </div>
  );
};

export const getCellColumn = Indicator.getCellColumn;
