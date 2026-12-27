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
import { Select } from "@synnaxlabs/lyra/select";
import { Schematic } from "@synnaxlabs/pluto";
import type { text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useChange } from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

type Config = Schematic.Edge.Config;

const manualOf = (config: Config): boolean =>
  config.bends.length > 0 || config.segments.length > 0;

const MIXED_TRIGGER_PROPS = { placeholder: "Mixed" };

/** @returns the configs of the lines among the configs. */
export const linesOf = (
  configs: Map<string, Schematic.ElementConfig>,
): Map<string, Config> => {
  const lines = new Map<string, Config>();
  configs.forEach((cfg, key) => {
    if (Schematic.Edge.isConfig(cfg)) lines.set(key, cfg);
  });
  return lines;
};

export interface LineSectionProps {
  /** The selected lines, by key. Never empty. */
  configs: Map<string, Config>;
  /** How many elements the selection holds, not counting group boxes. */
  total: number;
}

const useLines = ({ configs, total }: LineSectionProps) => {
  const change = useChange();
  return {
    all: [...configs.values()],
    edit: (fn: (config: Config) => Config): void =>
      change(Array.from(configs, ([key, base]) => ({ key, base, next: fn(base) }))),
    reach: <MultiEdit.Reach count={configs.size} total={total} />,
  };
};

/** Sets the type and width of every selected line. A field that differs shows Mixed. */
export const LineStyleSection = (props: LineSectionProps): ReactElement => {
  const { all, edit, reach } = useLines(props);
  return (
    <Form.Section title="Line style" actions={reach}>
      <Input.Item label="Type" padHelpText={false}>
        <Schematic.Edge.Segmented.SelectVariant
          value={MultiEdit.common(all.map((c) => c.variant))}
          onChange={(variant: Schematic.Edge.Variant) =>
            edit((c) => Schematic.Edge.changeVariant(c, variant))
          }
          triggerProps={MIXED_TRIGGER_PROPS}
        />
      </Input.Item>
      <Input.Item label="Width" padHelpText={false}>
        <Input.Numeric
          {...Schematic.Edge.Segmented.WIDTH_INPUT_PROPS}
          value={MultiEdit.common(all.map((c) => c.strokeWidth))}
          placeholder="Mixed"
          onChange={(strokeWidth) => edit((c) => ({ ...c, strokeWidth }))}
        />
      </Input.Item>
    </Form.Section>
  );
};

/** Shows or hides the labels of every selected line, and sets their text and size. */
export const LineLabelSection = (props: LineSectionProps): ReactElement => {
  const { all, edit, reach } = useLines(props);
  const editLabel = (label: Partial<schematic.EdgeLabel>): void =>
    edit((c) => ({ ...c, label: { ...c.label, ...label } }));
  const labelText = MultiEdit.common(all.map((c) => c.label.text));
  return (
    <Form.Section title="Line label" actions={reach}>
      <Input.Item label="Show" padHelpText={false}>
        <Input.Switch
          value={all[0]?.label.hidden !== true}
          onChange={(v) => editLabel({ hidden: !v })}
        />
      </Input.Item>
      <Input.Item label="Text" padHelpText={false}>
        <Input.Text
          value={labelText ?? ""}
          placeholder={labelText == null ? "Mixed" : undefined}
          onChange={(text) => editLabel({ text })}
          selectOnFocus
        />
      </Input.Item>
      <Input.Item label="Size" padHelpText={false}>
        <Select.Text.Level
          value={MultiEdit.common(all.map((c) => c.label.level))}
          onChange={(level: text.Level) => editLabel({ level })}
        />
      </Input.Item>
    </Form.Section>
  );
};

/** Tells whether the selected lines have paths that a person set, and resets them. */
export const LineRouteSection = (props: LineSectionProps): ReactElement => {
  const { all, edit, reach } = useLines(props);
  const manualCount = all.filter(manualOf).length;
  return (
    <Schematic.Edge.Segmented.RouteSection
      manual={manualCount === 0 ? false : manualCount === all.length ? true : undefined}
      onReset={() => edit((c) => ({ ...c, bends: [], segments: [] }))}
      note={reach}
    />
  );
};
