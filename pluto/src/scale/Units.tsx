// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

export interface UnitsProps {
  scale: Pick<scale.Scale, "inputUnit" | "outputUnit">;
}

/** The units that a scale turns into each other, as "V → psi", or the one it has. */
export const Units = ({
  scale: { inputUnit, outputUnit },
}: UnitsProps): ReactElement => (
  <Text.Text el="span" level="small" color={9} overflow="nowrap">
    {[inputUnit, outputUnit].filter((unit) => unit !== "").join(" → ")}
  </Text.Text>
);
