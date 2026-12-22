// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Direction, Schematic } from "@synnaxlabs/pluto";
import type { direction, location, text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { LineLabelSection, linesOf } from "@/feature/schematic/toolbar/LineSections";
import { Reach, type TabProps, useChange } from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

type Label = Schematic.Node.Label.Config;

// The labels of the symbols among the configs, by element key.
const labelsOf = (
  configs: Map<string, Schematic.ElementConfig>,
): Map<string, Label> => {
  const labels = new Map<string, Label>();
  configs.forEach((cfg, key) => {
    if (isLabeled(cfg)) labels.set(key, cfg.label);
  });
  return labels;
};

type Labeled = Schematic.Node.LabeledNodeConfig;

const isLabeled = (config: Schematic.ElementConfig): config is Labeled =>
  Schematic.Node.isConfig(config) && Schematic.Node.isLabeled(config);

// The label of a button or a page reference is its face, so Show never hides it.
const canHide = (cfg?: Schematic.ElementConfig): boolean =>
  cfg?.variant !== "button" && cfg?.variant !== "off_page_reference";

/** @returns whether the Label tab has a field for any of the configs. */
export const hasLabel = (configs: Map<string, Schematic.ElementConfig>): boolean =>
  labelsOf(configs).size > 0 || linesOf(configs).size > 0;

/**
 * The look of the labels of several symbols and lines. A field whose value differs
 * across the elements shows Mixed, and Show reads the first label that it can hide. The
 * name and the label text of a symbol stay its own.
 */
export const LabelTab = ({ configs, total }: TabProps): ReactElement => {
  const handleChange = useChange();
  const labels = labelsOf(configs);
  const common = <K extends keyof Label>(key: K): Label[K] | undefined =>
    MultiEdit.common([...labels.values()].map((l) => l[key]));
  const update = (change: (base: Labeled) => Labeled): void => {
    const updates: schematic.SetChangedArgs[] = [];
    configs.forEach((base, key) => {
      if (isLabeled(base)) updates.push({ key, base, next: change(base) });
    });
    handleChange(updates.filter(({ base, next }) => next !== base));
  };
  const handleLabel = <K extends keyof Label>(key: K, value: Label[K]): void =>
    update((base) =>
      key === "hidden" && !canHide(base)
        ? base
        : { ...base, label: { ...base.label, [key]: value } },
    );
  const side = MultiEdit.common(
    [...configs.values()].filter(isLabeled).map(Schematic.Node.labelSide),
  );
  const handleSide = (side: location.Outer): void =>
    update((base) => ({ ...base, places: Schematic.Node.moveLabel(base, side) }));
  const lines = linesOf(configs);
  const hideable = [...labels.keys()].find((key) => canHide(configs.get(key)));
  return (
    <Form.Sections x>
      {labels.size > 0 && (
        <Form.Section
          title="Label"
          actions={<Reach count={labels.size} total={total} />}
        >
          {hideable != null && (
            <Input.Item label="Show">
              <Input.Switch
                value={labels.get(hideable)?.hidden !== true}
                onChange={(v) => handleLabel("hidden", !v)}
              />
            </Input.Item>
          )}
          <Input.Item label="Wrap width">
            <Input.Numeric
              value={common("maxInlineSize")}
              placeholder="Mixed"
              onChange={(v) => handleLabel("maxInlineSize", v)}
              endContent="px"
              bounds={Schematic.Node.Label.WRAP_WIDTH_BOUNDS}
              integer
              dragScale={Schematic.Node.Label.WRAP_WIDTH_DRAG_SCALE}
            />
          </Input.Item>
          <Input.Item label="Size">
            <Select.Text.Level
              value={common("level")}
              onChange={(v: text.Level) => handleLabel("level", v)}
            />
          </Input.Item>
          <Input.Item label="Alignment">
            <Select.Flex.Alignment
              value={common("align")}
              onChange={(v: Flex.Alignment) => handleLabel("align", v)}
            />
          </Input.Item>
          <Input.Item label="Direction">
            <Direction.Select
              value={common("direction")}
              onChange={(v: direction.Direction) => handleLabel("direction", v)}
              yDirection="down"
            />
          </Input.Item>
          <Input.Item label="Position">
            <Schematic.Node.Orientation.Select
              value={{ inner: "top", outer: side }}
              onChange={(v) => v.outer !== "center" && handleSide(v.outer)}
              hideInner
            />
          </Input.Item>
        </Form.Section>
      )}
      {lines.size > 0 && (
        <LineLabelSection
          configs={lines}
          onChange={handleChange}
          note={<Reach count={lines.size} total={total} />}
        />
      )}
    </Form.Sections>
  );
};
