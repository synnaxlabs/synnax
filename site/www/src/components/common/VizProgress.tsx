// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { CSSProperties, ReactElement } from "react";

interface VizProgressProps {
  steps: Array<{ duration: number }>;
  stepIndex: number;
  playKey: string;
}

export const VizProgress = ({
  steps,
  stepIndex,
  playKey,
}: VizProgressProps): ReactElement => (
  <div className="viz-progress">
    {steps.map((s, i) => (
      <div
        key={i === stepIndex ? playKey : i}
        className={`viz-dot${i === stepIndex ? " viz-dot--active" : ""}`}
        style={
          i === stepIndex
            ? ({ "--step-duration": `${s.duration}ms` } as CSSProperties)
            : undefined
        }
      />
    ))}
  </div>
);
