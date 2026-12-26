// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createSlice, type PayloadAction } from "@reduxjs/toolkit";
import { table } from "@synnaxlabs/client";
import type { Drift } from "@synnaxlabs/drift";
import { type Control, control, Properties } from "@synnaxlabs/pluto";
import * as z from "zod";

import { Window } from "@/session/window";

const positionZ = z.enum(["center", "top_left"]);
export type Position = z.infer<typeof positionZ>;

export const toolbarTabZ = z.enum(["cells", "properties"]);
export type ToolbarTab = z.infer<typeof toolbarTabZ>;

const stateZ = z.object({
  editable: z.boolean().default(true),
  selectedCells: z.array(z.string()).default([]),
  lastSelected: z.string().nullable().default(null),
  /** Whether the column letters and row numbers show outside edit mode. */
  indicatorsVisible: z.boolean().default(false),
  /** Where the table sits in its tab. */
  position: positionZ.default("center"),
  /** The tab that the toolbar shows. */
  toolbarTab: toolbarTabZ.default("cells"),
  /** Whether a click on a cell type changes the selected cells to it. */
  changing: z.boolean().default(false),
  /** The last tab selected in a cell's properties form. */
  propertiesTab: Properties.tabKeyZ.optional(),
  controlStatus: control.statusZ.default("released"),
});
export interface State extends z.infer<typeof stateZ> {}
export interface NewState extends z.input<typeof stateZ> {}

export const ZERO_STATE = stateZ.parse({});

const copiedCellZ = table.cellZ.omit({ key: true });
/** A cell whose properties were copied. */
export interface CopiedCell extends z.infer<typeof copiedCellZ> {}

const windowStateZ = z.record(z.string(), stateZ).default({});

export const sliceStateZ = z.object({
  version: z.literal(0).default(0),
  /** A window is a viewport, so each holds its own view of every table it shows. */
  windows: z.record(z.string(), windowStateZ).default({}),
  /** The block of cells whose properties were copied last, by row, for a paste. */
  copied: copiedCellZ.array().array().nullable().default(null),
});
export interface SliceState extends z.infer<typeof sliceStateZ> {}

export const ZERO_SLICE_STATE = sliceStateZ.parse({});

export const SLICE_NAME = "table";

export interface StoreState extends Drift.StoreState {
  [SLICE_NAME]: SliceState;
}

export interface KeyedPayload extends Window.OptionalKeyParams {
  key: table.Key;
}

export interface CreatePayload extends KeyedPayload, NewState {}

export interface SetSelectedCellsPayload extends KeyedPayload {
  cells: string[];
  anchor?: string | null;
  /** Whether a drop of a cell type made the selection, which opens the cell types. */
  placed?: boolean;
}

export interface SetEditablePayload extends KeyedPayload {
  editable?: boolean;
}

export interface SetIndicatorsVisiblePayload extends KeyedPayload {
  indicatorsVisible: boolean;
}

export interface SetPositionPayload extends KeyedPayload {
  position: Position;
}

export interface SelectToolbarTabPayload extends KeyedPayload {
  tab: ToolbarTab;
}

export interface SetChangingPayload extends KeyedPayload {
  changing: boolean;
}

export interface SetPropertiesTabPayload extends KeyedPayload {
  tab: Properties.TabKey;
}

export interface SetControlStatusPayload extends KeyedPayload {
  status: Control.Status;
}

export interface RemovePayload {
  keys: string[];
}

export interface CopyPropertiesPayload {
  cells: CopiedCell[][];
}

// Without a selection, Properties holds the settings of the whole table, so it stays.
const clearSelection = (state: State): void => {
  state.selectedCells = [];
  state.lastSelected = null;
  state.changing = false;
};

const withSelectedState = Window.createWithDocumentHandler(stateZ);
const initializeDocument = Window.createDocumentInitializer(stateZ);

export const { actions, reducer } = createSlice({
  name: SLICE_NAME,
  initialState: ZERO_SLICE_STATE,
  reducers: {
    create: initializeDocument<CreatePayload, SliceState>,
    setSelectedCells: withSelectedState<SetSelectedCellsPayload, SliceState>(
      (state, { payload }) => {
        state.selectedCells = payload.cells;
        if (payload.anchor !== undefined) state.lastSelected = payload.anchor;
        state.changing = false;
        state.toolbarTab =
          payload.cells.length > 0 && payload.placed !== true ? "properties" : "cells";
      },
    ),
    setEditable: withSelectedState<SetEditablePayload, SliceState>(
      (state, { payload: { editable } }) => {
        state.editable = editable ?? !state.editable;
        if (!state.editable) clearSelection(state);
      },
    ),
    setIndicatorsVisible: withSelectedState<SetIndicatorsVisiblePayload, SliceState>(
      (state, { payload: { indicatorsVisible } }) => {
        state.indicatorsVisible = indicatorsVisible;
      },
    ),
    setPosition: withSelectedState<SetPositionPayload, SliceState>(
      (state, { payload: { position } }) => {
        state.position = position;
      },
    ),
    selectToolbarTab: withSelectedState<SelectToolbarTabPayload, SliceState>(
      (state, { payload: { tab } }) => {
        state.toolbarTab = tab;
        // A table has no cell to add, so with cells selected a click on a type can only
        // change them.
        state.changing = tab === "cells" && state.selectedCells.length > 0;
      },
    ),
    setChanging: withSelectedState<SetChangingPayload, SliceState>(
      (state, { payload: { changing } }) => {
        state.changing = changing;
        state.toolbarTab = changing ? "cells" : "properties";
      },
    ),
    setPropertiesTab: withSelectedState<SetPropertiesTabPayload, SliceState>(
      (state, { payload: { tab } }) => {
        state.propertiesTab = tab;
      },
    ),
    setControlStatus: withSelectedState<SetControlStatusPayload, SliceState>(
      (state, { payload: { status } }) => {
        state.controlStatus = status;
        if (status !== "acquired") return;
        clearSelection(state);
        state.editable = false;
      },
    ),
    remove: (state, { payload }: PayloadAction<RemovePayload>) => {
      Window.removeDocuments(state, payload.keys);
    },
    copyProperties: (state, { payload }: PayloadAction<CopyPropertiesPayload>) => {
      state.copied = payload.cells;
    },
  },
  extraReducers: Window.handleRemoved,
});

export const {
  create,
  setSelectedCells,
  setEditable,
  setIndicatorsVisible,
  setPosition,
  selectToolbarTab,
  setChanging,
  setPropertiesTab,
  setControlStatus,
  remove,
  copyProperties,
} = actions;

export type Action = ReturnType<(typeof actions)[keyof typeof actions]>;

const purgeState = (state: State): State => {
  state.controlStatus = "released";
  clearSelection(state);
  return state;
};

// Copied properties wait for a paste in this session only.
const purgeSliceState = <S extends StoreState>(state: S): S => {
  Window.purgeDocuments(state[SLICE_NAME], purgeState);
  state[SLICE_NAME].copied = null;
  return state;
};

export const PERSIST_EXCLUDE = [purgeSliceState];

export const MIDDLEWARE = [
  Window.createInjectKeyMiddleware([
    create,
    setSelectedCells,
    setEditable,
    setIndicatorsVisible,
    setPosition,
    selectToolbarTab,
    setChanging,
    setPropertiesTab,
    setControlStatus,
  ]),
];
