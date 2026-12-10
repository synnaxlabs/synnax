// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createSlice, type PayloadAction } from "@reduxjs/toolkit";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import * as z from "zod";

export const SLICE_NAME = "shortcut";

const parses = (text: string): boolean => {
  try {
    Shortcut.parse(text);
    return true;
  } catch {
    return false;
  }
};

// A key that does not parse, such as one a newer Console stored, would stop the Console
// at start. The change to its command drops, so the command keeps its default keys.
const keysZ = z
  .record(z.string(), z.array(z.string()))
  .default({})
  .transform((keys) =>
    Object.fromEntries(Object.entries(keys).filter(([, texts]) => texts.every(parses))),
  );

export const sliceStateZ = z
  .object({
    version: z.literal(0).default(0),
    /**
     * The keys a person set, by command. They replace the command's default keys, and
     * an empty list turns its keys off. A command with no entry keeps its defaults.
     */
    keys: keysZ,
    /** Whether a key that types a character runs no command without a modifier. */
    singleKeysDisabled: z.boolean().default(false),
  })
  .prefault({});

export interface SliceState extends z.output<typeof sliceStateZ> {}

export interface StoreState {
  [SLICE_NAME]: SliceState;
}

export const ZERO_SLICE_STATE: SliceState = sliceStateZ.parse({});

export interface SetKeysPayload {
  command: string;
  keys: string[];
}

export const { actions, reducer } = createSlice({
  name: SLICE_NAME,
  initialState: ZERO_SLICE_STATE,
  reducers: {
    setKeys: (state, { payload: { command, keys } }: PayloadAction<SetKeysPayload>) => {
      state.keys[command] = keys;
    },
    resetKeys: (state, { payload }: PayloadAction<string>) => {
      delete state.keys[payload];
    },
    resetAllKeys: (state) => {
      state.keys = {};
    },
    setSingleKeysDisabled: (state, { payload }: PayloadAction<boolean>) => {
      state.singleKeysDisabled = payload;
    },
  },
});

export const { setKeys, resetKeys, resetAllKeys, setSingleKeysDisabled } = actions;

export type Action = ReturnType<(typeof actions)[keyof typeof actions]>;
