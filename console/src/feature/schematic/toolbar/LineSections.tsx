// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Schematic } from "@synnaxlabs/pluto";
import type { text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { MultiEdit } from "@/platform/multiedit";

type Config = Schematic.Edge.Config;

const { Segmented } = Schematic.Edge;

const manualOf = (config: Config): boolean =>
  config.bends.length > 0 || config.segments.length > 0;

export interface LineSectionsProps {
  /** The selected lines, by key. Never empty. */
  configs: Map<string, Config>;
  /** Called with the config of every selected line, before and after the edit. */
  onChange: (updates: Array<MultiEdit.Update<Config>>) => void;
}

/**
 * Edits every selected line at once: its type and width, its label, and its path. A
 * field shows the value of the first line.
 */
export const LineSections = ({
  configs,
  onChange,
}: LineSectionsProps): ReactElement => {
  const all = [...configs.values()];
  const [first] = all;
  const edit = (
    fn: (config: Config) => Config,
    only: (config: Config) => boolean = () => true,
  ): void =>
    onChange(
      Array.from(configs)
        .filter(([, config]) => only(config))
        .map(([key, base]) => ({ key, base, next: fn(base) })),
    );
  const editLabel = (label: Partial<schematic.EdgeLabel>): void =>
    edit((c) => ({ ...c, label: { ...c.label, ...label } }));
  const manual = all.filter(manualOf).length;
  const handleReset = () => edit((c) => ({ ...c, bends: [], segments: [] }), manualOf);
  return (
    <>
      <Segmented.StyleSection title="Line style">
        <Input.Item label="Type" padHelpText={false}>
          <Segmented.SelectVariant
            value={first.variant}
            onChange={(variant: Schematic.Edge.Variant) =>
              edit((c) => schematic.edgeConfigZ.parse({ ...c, variant }))
            }
          />
        </Input.Item>
        <Input.Item label="Width" padHelpText={false}>
          <Input.Numeric
            {...Segmented.WIDTH_INPUT_PROPS}
            value={first.strokeWidth}
            onChange={(strokeWidth) => edit((c) => ({ ...c, strokeWidth }))}
          />
        </Input.Item>
      </Segmented.StyleSection>
      <Form.Section title="Line labels">
        <Input.Item label="Text" padHelpText={false}>
          <Input.Text
            value={first.label.text}
            onChange={(text) => editLabel({ text })}
            selectOnFocus
          />
        </Input.Item>
        <Input.Item label="Size" padHelpText={false}>
          <Select.Text.Level
            value={first.label.level}
            onChange={(level: text.Level) => editLabel({ level })}
          />
        </Input.Item>
      </Form.Section>
      <Form.Section
        title="Route"
        actions={manual > 0 && <Segmented.ResetRoute onClick={handleReset} />}
      >
        <Segmented.RouteField
          manual={manual === 0 ? false : manual === all.length ? true : undefined}
        />
      </Form.Section>
    </>
  );
};
