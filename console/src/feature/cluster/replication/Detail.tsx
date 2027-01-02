// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Rate } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";

const B = "cluster-policy-dialog";

type Reduced = replication.ReducedSamples;

/** @returns in what detail the samples are copied, in a few words. */
export const detailText = (samples: replication.Samples): string =>
  samples.type === "all" ? "Every sample" : samples.rate.toString();

const ALL: replication.Samples = { type: "all" };
const START: Reduced = { type: "reduced", rate: Rate.hz(1), aggregation: "average" };
const BOUNDS = { lower: 0.001, upper: 1_000_000 };

export interface DetailFieldsProps {
  value: replication.Samples;
  onChange: (value: replication.Samples) => void;
}

/** Chooses between every sample and at most some samples a second. */
export const DetailFields = ({ value, onChange }: DetailFieldsProps): ReactElement => {
  // The last choice comes back when a person looks at "Every sample" and returns.
  const [reduced, setReduced] = useState(value.type === "reduced" ? value : START);
  const handleChange = (next: Partial<Reduced>): void => {
    const changed = { ...reduced, ...next };
    setReduced(changed);
    onChange(changed);
  };
  return (
    <>
      <Input.Item label="Detail" padHelpText={false} className={CSS.BE(B, "detail")}>
        <Select.Buttons<replication.SamplesType>
          value={value.type}
          onChange={(next: replication.SamplesType) =>
            onChange(next === "all" ? ALL : reduced)
          }
          className={CSS.BE(B, "modes")}
        >
          <Select.Item<replication.SamplesType> itemKey="all">Every sample</Select.Item>
          <Select.Item<replication.SamplesType> itemKey="reduced">
            Fewer samples
          </Select.Item>
        </Select.Buttons>
      </Input.Item>
      {value.type === "reduced" && (
        <>
          <Input.Item label="Sample rate" padHelpText={false}>
            <Input.Numeric
              value={value.rate.valueOf()}
              onChange={(rate) => handleChange({ rate: Rate.hz(rate) })}
              bounds={BOUNDS}
              endContent="Hz"
              showDragHandle={false}
            />
          </Input.Item>
          <Input.Item label="Each one is" padHelpText={false}>
            <Select.Simple<Reduced["aggregation"]>
              resourceName="value"
              searchHidden
              allowNone={false}
              variant="floating"
              value={value.aggregation}
              onChange={(aggregation: Reduced["aggregation"]) =>
                handleChange({ aggregation })
              }
            >
              <Select.Item itemKey="average">The average</Select.Item>
              <Select.Item itemKey="min_max">The minimum and maximum</Select.Item>
              <Select.Item itemKey="decimate">A sample as recorded</Select.Item>
            </Select.Simple>
          </Input.Item>
        </>
      )}
    </>
  );
};
