// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { useSelector } from "react-redux";

import {
  SLICE_NAME,
  type SliceState,
  type StoreState,
  ZERO_STATE,
} from "@/session/icd/slice";
import { Window } from "@/session/window";

const selectSliceState = (state: StoreState): SliceState => state[SLICE_NAME];

const selectState = (state: StoreState, key: icd.Key) =>
  Window.selectDocument(state, selectSliceState(state), key) ?? ZERO_STATE;

/** @returns the keys of the messages selected in this window's editor of the ICD. */
export const useSelectSelected = (key: icd.Key): icd.MessageKey[] =>
  useSelector((state: StoreState) => selectState(state, key).selected);

/** @returns the field that this window's editor of the ICD focuses next, if any. */
export const useSelectFocused = (key: icd.Key): icd.FieldKey | undefined =>
  useSelector((state: StoreState) => selectState(state, key).focused);

/** @returns whether this window just created the ICD and has not focused its name. */
export const useSelectCreated = (key: icd.Key): boolean =>
  useSelector((state: StoreState) => selectState(state, key).created);
