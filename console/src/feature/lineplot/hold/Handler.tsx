// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { lineplot } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { ReactElement } from "react";

import { Session } from "@/session";

/** Pauses or resumes the live plotting of a plot. */
export const COMMAND = "lineplot_toggle_hold";

export interface HandlerProps {
  pKey: lineplot.Key;
}

/** Provides the hold command of a plot. Render it only while the plot takes edits. */
export const Handler = ({ pKey }: HandlerProps): ReactElement => {
  const dispatch = Session.useDispatch();
  const handleRun = (): void => {
    dispatch(Session.LinePlot.setControlHold({ key: pKey }));
  };
  return <Shortcut.Handler command={COMMAND} onRun={handleRun} />;
};
