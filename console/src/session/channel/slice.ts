// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createSlice, type PayloadAction } from "@reduxjs/toolkit";
import * as z from "zod";

export const SLICE_NAME = "channel";

const factZ = z.enum(["device", "port", "value"]);

/** A fact that the Channels toolbar shows at the end of each line. */
export type Fact = z.infer<typeof factZ>;

/** The facts of a line, in the order that it shows them. */
export const FACTS = factZ.options;

export const sliceStateZ = z.object({
  version: z.literal(0).default(0),
  toolbar: z
    .object({
      /** What the person turned off, so a fact added later shows. */
      hidden: z.array(factZ).default([]),
    })
    .prefault({}),
});

export interface SliceState extends z.infer<typeof sliceStateZ> {}

export interface StoreState {
  [SLICE_NAME]: SliceState;
}

export const ZERO_SLICE_STATE: SliceState = sliceStateZ.parse({});

const { actions, reducer } = createSlice({
  name: SLICE_NAME,
  initialState: ZERO_SLICE_STATE,
  reducers: {
    setHiddenFacts: ({ toolbar }, { payload }: PayloadAction<Fact[]>) => {
      toolbar.hidden = payload;
    },
  },
});

export const { setHiddenFacts } = actions;
export { reducer };

export type Action = ReturnType<(typeof actions)[keyof typeof actions]>;
