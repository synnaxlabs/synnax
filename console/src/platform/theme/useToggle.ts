// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Dispatch } from "@reduxjs/toolkit";
import { Theming } from "@synnaxlabs/lyra/theming";
import { useDispatch } from "react-redux";

import { Theme } from "@/session/theme";

export interface UseToggleReturn {
  /** The theme that a toggle switches to. */
  next: "light" | "dark";
  toggle: () => void;
}

/** Flips the color theme opposite the effective one. */
export const useToggle = (): UseToggleReturn => {
  const next = Theming.use().key === Theming.SYNNAX_DARK.key ? "light" : "dark";
  const dispatch = useDispatch<Dispatch<Theme.Action>>();
  return { next, toggle: () => dispatch(Theme.set(next)) };
};
