// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createSlice, type PayloadAction } from "@reduxjs/toolkit";
import type { project, resource } from "@synnaxlabs/client";

import { Project } from "@/session/project";

export const SLICE_NAME = "link";

/**
 * Transient progress of deep links, and of a record that waits on a change of project. A
 * pending link belongs to the launch that received it.
 */
export interface SliceState {
  /** Whether a received link waits on a project selection before it can open. */
  awaitingProject: boolean;
  /** An invite code a link brought, which the login surface fills in. */
  invite: Invite | null;
  /** The record that opens once its project is ready. */
  pending: Pending | null;
}

/** A record to open, and the project that holds it. */
export interface Pending {
  project: project.Key;
  resource: resource.ID;
}

export interface Invite {
  /** The key of the Core the invite is for. */
  core: string;
  code: string;
}

export interface StoreState {
  [SLICE_NAME]: SliceState;
}

export const ZERO_SLICE_STATE: SliceState = {
  awaitingProject: false,
  invite: null,
  pending: null,
};

const { actions, reducer } = createSlice({
  name: SLICE_NAME,
  initialState: ZERO_SLICE_STATE,
  reducers: {
    beginProjectWait: (state) => {
      state.awaitingProject = true;
    },
    endProjectWait: (state) => {
      state.awaitingProject = false;
    },
    receiveInvite: (state, { payload }: PayloadAction<Invite>) => {
      state.invite = payload;
    },
    clearInvite: (state) => {
      state.invite = null;
    },
    setPending: (state, { payload }: PayloadAction<Pending>) => {
      state.pending = payload;
    },
    clearPending: (state) => {
      state.pending = null;
    },
  },
  extraReducers: (builder) => {
    // The user went to a third project before the record could open.
    builder.addCase(Project.select, (state, { payload }) => {
      if (state.pending?.project !== payload) state.pending = null;
    });
  },
});

export const {
  beginProjectWait,
  endProjectWait,
  receiveInvite,
  clearInvite,
  setPending,
  clearPending,
} = actions;
export { reducer };

export type Action = ReturnType<(typeof actions)[keyof typeof actions]>;
