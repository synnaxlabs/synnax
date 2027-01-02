// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSelector } from "react-redux";

import { type Fact, SLICE_NAME, type StoreState } from "@/session/channel/slice";

const selectHiddenFacts = (state: StoreState): Fact[] =>
  state[SLICE_NAME].toolbar.hidden;

/** @returns the facts that the Channels toolbar leaves out of its lines. */
export const useSelectHiddenFacts = (): Fact[] => useSelector(selectHiddenFacts);
