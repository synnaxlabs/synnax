// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { bounds } from "@synnaxlabs/x";
import { type ReactElement, useRef, useState } from "react";

import { useFittedCoils } from "@/schematic/assembly/coilHosts";
import { Form as NodeForm } from "@/schematic/node/common/form";
import { Handle } from "@/schematic/node/common/handle";
import {
  beginEdit,
  type Edit,
  type Measurement,
  measurementsOf,
} from "@/schematic/node/symbol/measurements";

interface Props {
  configs: ReadonlyMap<string, schematic.ElementConfig>;
  onChange: (updates: schematic.SetChangedArgs[]) => void;
  reach?: (count: number) => ReactElement;
}

interface FieldProps extends Pick<Props, "onChange"> {
  targets: Measurement[];
  total: number;
}

const display = (v: number): number => Number(v.toFixed(2));

const helpOf = (
  targets: Measurement[],
  fitted: ReadonlySet<string>,
): string | undefined => {
  const { field, unit } = targets[0];
  if (field === "turns" || field === "tubeSize") {
    const { upper } = bounds.intersection(targets.map((t) => t.limits));
    const same = targets.every((t) => t.limits.upper === upper);
    const label = same ? `Maximum ${upper}` : `Maximum ${upper} for all coils`;
    if (field === "turns")
      return upper === 12 ? label : `${label} at the current coil depth and tube size.`;
    if (upper === 4) return label;
    const limiting = targets.filter((t) => t.limits.upper === upper);
    const room = limiting.some((t) => fitted.has(t.key))
      ? "increase coil depth or enlarge the tank"
      : "increase coil depth or scale";
    return limiting.some((t) => t.fitted?.turns === 1)
      ? `${label}. For a larger tube, ${room}.`
      : `${label}. Reduce turns or ${room}.`;
  }
  const max = targets.find((t) => t.value >= t.limits.upper);
  if (max != null) {
    const suffix =
      max.field === "probeDepth" && max.limits.upper < 10000 * max.scale
        ? " on this pipe"
        : "";
    return `Maximum ${display(max.limits.upper)}${unit === "px" ? " px" : unit}${suffix}`;
  }
  const min = targets.find((t) => t.value <= t.limits.lower);
  if (min != null)
    return `Minimum ${display(min.limits.lower)}${unit === "px" ? " px" : unit}`;
  return undefined;
};

const Field = ({ targets, total, onChange }: FieldProps): ReactElement => {
  const fitted = useFittedCoils();
  const first = targets[0];
  const common = targets.every((t) => display(t.value) === display(first.value))
    ? display(first.value)
    : undefined;
  const [live, setLive] = useState<number>();
  const drag = useRef<{ from: number; edit: Edit } | null>(null);
  const label =
    targets.length < total
      ? `${first.label} (${targets.length} of ${total})`
      : first.label;
  return (
    <Input.Item
      label={label}
      helpText={helpOf(targets, fitted)}
      align="start"
      padHelpText={false}
    >
      <Input.Numeric
        aria-label={first.label}
        endContent={first.unit}
        startContent={live != null && common == null ? "Δ" : undefined}
        integer={first.unit !== "px"}
        dragScale={
          first.unit === "px"
            ? NodeForm.DIMENSIONS_INPUT_PROPS.dragScale
            : { x: 0.1, y: 0.05 }
        }
        placeholder="Mixed"
        value={live ?? common}
        onDragStart={() => {
          drag.current = { from: common ?? 0, edit: beginEdit(targets) };
        }}
        onDragEnd={() => {
          drag.current = null;
          setLive(undefined);
        }}
        onChange={(v) => {
          const current = drag.current;
          if (current == null) return onChange(beginEdit(targets)(v, false).updates);
          const { value, updates } = current.edit(v - current.from, true);
          setLive(display(current.from + value));
          onChange(updates);
        }}
      />
    </Input.Item>
  );
};

/** The shape dimensions shared by one or more selected symbols. */
export const DimensionFields = ({ configs, onChange, reach }: Props): ReactElement => {
  const tubesOf = Handle.useTubes();
  const sections = Map.groupBy(measurementsOf(configs, tubesOf), (t) => t.section);
  return (
    <>
      {Array.from(sections, ([section, items]) => {
        const count = new Set(items.map((i) => i.key)).size;
        const fields = Map.groupBy(items, (t) => t.field);
        return (
          <Form.Section key={section} title={section} actions={reach?.(count)}>
            {Array.from(fields, ([key, targets]) => (
              <Field key={key} targets={targets} total={count} onChange={onChange} />
            ))}
          </Form.Section>
        );
      })}
    </>
  );
};
