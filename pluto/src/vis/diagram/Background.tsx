// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useEffect } from "react";

import { Aether } from "@/aether";
import { diagram } from "@/vis/diagram/aether";
import { useContext } from "@/vis/diagram/Context";

const Grid = ({ snap }: diagram.GridState): null => {
  const { setState } = Aether.useLifecycle({
    type: diagram.Grid.TYPE,
    schema: diagram.Grid.z,
    initialState: { snap },
  });
  useEffect(() => setState({ snap }), [snap, setState]);
  return null;
};

/**
 * The dot grid of an editable diagram. It draws on the lower canvas, under every
 * backdrop and fill.
 */
export const Background = (): ReactElement | null => {
  const { editable, snap: state } = useContext();
  if (!editable) return null;
  return (
    <Grid snap={state == null ? "none" : state.disabled ? "disabled" : "enabled"} />
  );
};
Background.displayName = "Diagram.Background";
