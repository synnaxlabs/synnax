// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table

import (
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// minCellDim is the floor enforced on row and column sizes.
const minCellDim = 32

// deriveKey returns the index-th key derived from base. Both reducers run the same
// scheme so optimistic client state agrees with the server.
func deriveKey(base string, index int) string {
	if len(base) < 36 {
		return fmt.Sprintf("%s-%04x", base, index)
	}
	return base[:32] + fmt.Sprintf("%04x", index)
}

// cellAt returns the cell of a new row or column where it crosses the index-th column
// or row, which has the given key: the one that cells holds for it, or else a copy of
// the template.
func cellAt(cells map[string]Cell, template Cell, key string, index int) Cell {
	if c, ok := cells[key]; ok {
		return c
	}
	template.Key = deriveKey(template.Key, index)
	return template
}

// rowIndex returns the index of the row with the given key, or -1 if no row has it.
func rowIndex(rows []Row, key string) int {
	return slices.IndexFunc(rows, func(r Row) bool { return r.Key == key })
}

// colIndex returns the index of the column with the given key, or -1 if no column has
// it.
func colIndex(cols []Column, key string) int {
	return slices.IndexFunc(cols, func(c Column) bool { return c.Key == key })
}

// rowKeys returns the key of each row, in order.
func rowKeys(rows []Row) []string {
	return lo.Map(rows, func(r Row, _ int) string { return r.Key })
}

// colKeys returns the key of each column, in order.
func colKeys(cols []Column) []string {
	return lo.Map(cols, func(c Column, _ int) string { return c.Key })
}

// frozenAfterMove returns the key of the last frozen row or column once the one at
// index from has moved to index to, or nil when none is left. The frozen ones are the
// first of keys, up to the one that frozen names. One that moves in among them joins
// them, and one that moves out leaves them. A frozen that keys does not hold stays.
func frozenAfterMove(frozen *string, keys []string, from, to int) *string {
	if frozen == nil {
		return nil
	}
	count := slices.Index(keys, *frozen) + 1
	if count == 0 {
		return frozen
	}
	wasFrozen, isFrozen := from < count, to < count
	if wasFrozen && !isFrozen {
		count--
	} else if isFrozen && !wasFrozen {
		count++
	}
	if count == 0 {
		return nil
	}
	keys = move(keys, from, min(to, len(keys)-1))
	return &keys[count-1]
}

// removeRowAt removes the row at index idx.
func removeRowAt(state *Table, idx int) {
	// A removed row leaves the frozen rows as one that moves past the last row does.
	state.FrozenRow = frozenAfterMove(
		state.FrozenRow, rowKeys(state.Rows), idx, len(state.Rows),
	)
	state.Rows = slices.Delete(state.Rows, idx, idx+1)
}

// removeColAt removes the column at index idx, with its cell in each row.
func removeColAt(state *Table, idx int) {
	state.FrozenColumn = frozenAfterMove(
		state.FrozenColumn, colKeys(state.Columns), idx, len(state.Columns),
	)
	state.Columns = slices.Delete(state.Columns, idx, idx+1)
	for i := range state.Rows {
		state.Rows[i].Cells = slices.Delete(state.Rows[i].Cells, idx, idx+1)
	}
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// table.
func (CreatePayload) Handle(Table) (Table, error) {
	return Table{}, actions.CoreOnlyError("a table create")
}

// Handle inserts a row with the given key at the given index, with one cell for each
// column. Sizes clamp up to minCellDim; indices clamp down to the end of the rows
// slice. Returns a validation error if the key is empty.
func (p AddRowPayload) Handle(state Table) (Table, error) {
	if p.Key == "" {
		return Table{}, errors.Wrap(validate.ErrValidation, "row key is required")
	}
	row := Row{
		Key:   p.Key,
		Size:  max(p.Size, minCellDim),
		Cells: make([]Cell, len(state.Columns)),
	}
	for i, c := range state.Columns {
		row.Cells[i] = cellAt(p.Cells, p.CellTemplate, c.Key, i)
	}
	idx := min(int(p.Index), len(state.Rows))
	state.Rows = slices.Insert(state.Rows, idx, row)
	return state, nil
}

// Handle removes the row with the given key and its cells. No-op if no row has the key.
func (p RemoveRowPayload) Handle(state Table) (Table, error) {
	idx := rowIndex(state.Rows, p.Key)
	if idx == -1 {
		return state, nil
	}
	removeRowAt(&state, idx)
	return state, nil
}

// Handle inserts a column with the given key at the given index, with one cell for each
// row, mirroring AddRow with axes swapped. Returns a validation error if the key is
// empty.
func (p AddColPayload) Handle(state Table) (Table, error) {
	if p.Key == "" {
		return Table{}, errors.Wrap(validate.ErrValidation, "column key is required")
	}
	idx := min(int(p.Index), len(state.Columns))
	col := Column{Key: p.Key, Size: max(p.Size, minCellDim)}
	state.Columns = slices.Insert(state.Columns, idx, col)
	for i := range state.Rows {
		row := &state.Rows[i]
		cell := cellAt(p.Cells, p.CellTemplate, row.Key, i)
		row.Cells = slices.Insert(row.Cells, idx, cell)
	}
	return state, nil
}

// Handle removes the column with the given key and its cell in every row. No-op if no
// column has the key.
func (p RemoveColPayload) Handle(state Table) (Table, error) {
	idx := colIndex(state.Columns, p.Key)
	if idx == -1 {
		return state, nil
	}
	removeColAt(&state, idx)
	return state, nil
}

// Handle resizes the row with the given key. Sizes below the minimum cell dimension are
// clamped up to the floor. No-op if no row has the key.
func (p ResizeRowPayload) Handle(state Table) (Table, error) {
	idx := rowIndex(state.Rows, p.Key)
	if idx == -1 {
		return state, nil
	}
	state.Rows[idx].Size = max(p.Size, minCellDim)
	return state, nil
}

// Handle resizes the column with the given key. Sizes below the minimum cell dimension
// are clamped up to the floor. No-op if no column has the key.
func (p ResizeColPayload) Handle(state Table) (Table, error) {
	idx := colIndex(state.Columns, p.Key)
	if idx == -1 {
		return state, nil
	}
	state.Columns[idx].Size = max(p.Size, minCellDim)
	return state, nil
}

// move relocates the element at from to index to, shifting the elements between them by
// one.
func move[T any](s []T, from, to int) []T {
	v := s[from]
	return slices.Insert(slices.Delete(s, from, from+1), to, v)
}

// Handle moves the row with key p.Key to index p.To, clamping p.To to the last row.
// No-op if no row has the key.
func (p MoveRowPayload) Handle(state Table) (Table, error) {
	from := rowIndex(state.Rows, p.Key)
	if from == -1 {
		return state, nil
	}
	to := min(int(p.To), len(state.Rows)-1)
	state.FrozenRow = frozenAfterMove(state.FrozenRow, rowKeys(state.Rows), from, to)
	state.Rows = move(state.Rows, from, to)
	return state, nil
}

// Handle moves the column with key p.Key to index p.To, clamping p.To to the last
// column, and moves the matching cell in every row. No-op if no column has the key.
func (p MoveColPayload) Handle(state Table) (Table, error) {
	from := colIndex(state.Columns, p.Key)
	if from == -1 {
		return state, nil
	}
	to := min(int(p.To), len(state.Columns)-1)
	state.FrozenColumn = frozenAfterMove(
		state.FrozenColumn, colKeys(state.Columns), from, to,
	)
	state.Columns = move(state.Columns, from, to)
	for i := range state.Rows {
		state.Rows[i].Cells = move(state.Rows[i].Cells, from, to)
	}
	return state, nil
}

// cellPos is the position of a cell in a table.
type cellPos struct{ row, col int }

// cellPositions returns the position of every cell in the table, by cell key.
func cellPositions(rows []Row) map[string]cellPos {
	pos := make(map[string]cellPos)
	for r, row := range rows {
		for c, cell := range row.Cells {
			pos[cell.Key] = cellPos{row: r, col: c}
		}
	}
	return pos
}

// Handle replaces the config of the cell with the key p.Cell.Key, and keeps its format.
// No-op if no row holds a cell with that key.
func (p SetCellPayload) Handle(state Table) (Table, error) {
	p.setIn(state.Rows, cellPositions(state.Rows))
	return state, nil
}

// setIn is Handle for a caller that holds the positions of the cells in rows.
func (p SetCellPayload) setIn(rows []Row, posOf map[string]cellPos) {
	if pos, ok := posOf[p.Cell.Key]; ok {
		rows[pos.row].Cells[pos.col].Config = p.Cell.Config
	}
}

// reduceBatch returns what Reduce returns. It reads the positions of the cells once for
// all the set_cell actions between two actions that can move a cell, so a large batch
// of them takes linear time.
func reduceBatch(state Table, acts ...Action) (Table, error) {
	var (
		posOf map[string]cellPos
		err   error
	)
	for i, a := range acts {
		if a.Type == ActionTypeSetCell && a.SetCell != nil {
			if posOf == nil {
				posOf = cellPositions(state.Rows)
			}
			a.SetCell.setIn(state.Rows, posOf)
			continue
		}
		if !keepsCellPositions(a.Type) {
			posOf = nil
		}
		if state, err = Reduce(state, acts[i:i+1]...); err != nil {
			return Table{}, err
		}
	}
	return state, nil
}

// keepsCellPositions returns true if no action of the type adds, removes, or moves a
// cell. A path action reaches only the fields of a cell.
func keepsCellPositions(t string) bool {
	switch t {
	case ActionTypeSetCell,
		ActionTypeResizeRow,
		ActionTypeResizeCol,
		ActionTypeSet,
		ActionTypeRemove,
		ActionTypeInsert,
		ActionTypeMove:
		return true
	default:
		return false
	}
}

// Handle erases the selected cells. Fully-selected rows and columns are removed
// entirely; surviving cells in the selection take the template's config, keeping their
// keys and format. Keys that no row holds are skipped.
func (p EraseCellsPayload) Handle(state Table) (Table, error) {
	if len(p.Cells) == 0 {
		return state, nil
	}
	selected := set.New(p.Cells...)
	posOf := cellPositions(state.Rows)
	rowTally := make(map[int]int)
	colTally := make(map[int]int)
	for k := range selected {
		p, ok := posOf[k]
		if !ok {
			continue
		}
		rowTally[p.row]++
		colTally[p.col]++
	}
	fullRowIdx := []int{}
	for rowIdx, tally := range rowTally {
		if tally == len(state.Rows[rowIdx].Cells) {
			fullRowIdx = append(fullRowIdx, rowIdx)
		}
	}
	slices.Sort(fullRowIdx)
	fullColIdx := []int{}
	for colIdx, tally := range colTally {
		if tally == len(state.Rows) {
			fullColIdx = append(fullColIdx, colIdx)
		}
	}
	slices.Sort(fullColIdx)
	for _, idx := range slices.Backward(fullRowIdx) {
		removeRowAt(&state, idx)
	}
	for _, idx := range slices.Backward(fullColIdx) {
		removeColAt(&state, idx)
	}
	posOf = cellPositions(state.Rows)
	for k := range selected {
		if pos, ok := posOf[k]; ok {
			state.Rows[pos.row].Cells[pos.col].Config = p.Template
		}
	}
	return state, nil
}

// Handle applies the set to the table's name, group, project, gridlines, or frozen row
// or column, or to the config, fill, borders, alignment, or merge of a cell.
func (p SetPayload) Handle(state Table) (Table, error) {
	return apply(state, patch.Set(p))
}

// Handle applies the remove to the table's group, project, gridlines, or frozen row or
// column, or to the config, fill, borders, alignment, or merge of a cell.
func (p RemovePayload) Handle(state Table) (Table, error) {
	return apply(state, patch.Remove(p))
}

// Handle applies the insert to the config of a cell.
func (p InsertPayload) Handle(state Table) (Table, error) {
	return apply(state, patch.Insert(p))
}

// Handle applies the move to the config of a cell.
func (p MovePayload) Handle(state Table) (Table, error) {
	return apply(state, patch.Move(p))
}

// apply applies a path action to a field that the schema marks as editable. Any other
// path fails, except that a path through a row or cell that does not exist does
// nothing.
func apply[A patch.Action](state Table, a A) (Table, error) {
	c, err := patch.Begin(a)
	if err != nil {
		return Table{}, err
	}
	if err := state.Patch(c); err != nil {
		return Table{}, err
	}
	return state, nil
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }
