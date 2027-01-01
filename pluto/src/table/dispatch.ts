// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";

import { Flux } from "@/flux";
import { Merge } from "@/table/merge";
import { Scope } from "@/table/scope";
import { widenForSteps } from "@/table/steps";

const base = Flux.createDispatch<table.Key, table.Table, table.Action>({
  domain: (client) => client.tables,
  // The form of one cell and the preview of a resize skip the settle, because neither
  // changes which cells a merged cell holds.
  preprocess: (current, actions) =>
    widenForSteps(current, Merge.settle(current, actions)),
  tooLarge: {
    message: "Too many cells to change at once",
    description: "Add or change fewer rows or columns at once.",
  },
});

export const { useDispatch } = base;
export const useSingleDispatch = Scope.bindHook(base.useSingleDispatch);
export const useUndo = Scope.bindHook(base.useUndo);
export const useRedo = Scope.bindHook(base.useRedo);
