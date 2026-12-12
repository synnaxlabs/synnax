// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Color, Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import { linesOf, LineStyleSection } from "@/feature/schematic/toolbar/LineSections";
import {
  declaresTab,
  Reach,
  type TabProps,
  useChange,
} from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

type Config = Schematic.ElementConfig;

const SCALE_BOUNDS = { lower: 5, upper: 1000 };

const SECONDARY_COLORS: Array<[Schematic.MainColorField, string]> = [
  ["strokeColor", "Stroke"],
  ["fillColor", "Fill"],
  ["textColor", "Text"],
];

const filter = (
  configs: Map<string, Config>,
  keep: (config: Config) => boolean,
): Map<string, Config> => new Map([...configs].filter(([, c]) => keep(c)));

const colorRefsOf = (configs: Map<string, Config>): MultiEdit.ColorRef[] =>
  Array.from(configs).flatMap(([key, cfg]) =>
    MultiEdit.colorRefs(key, cfg, Schematic.COLOR_FIELDS),
  );

const colorsOf = (config: Config): boolean =>
  Schematic.COLOR_FIELDS.some(
    (f) => Category.FIELDS.get(config.variant)?.has(f) === true,
  );

/** @returns whether the Style tab has a field for any of the configs. */
export const hasStyle = (configs: Map<string, Config>): boolean =>
  declaresTab(configs, "style") || linesOf(configs).size > 0;

/**
 * The colors, the symbol size, and the line style of several elements. One Color field
 * sets the main color of each element. Stroke, Fill, and Text show for the elements
 * where they are not the main color.
 */
export const StyleTab = ({ configs, total }: TabProps): ReactElement => {
  const theme = Theming.use();
  const seriesColors = Color.useSeriesValues();
  const handleChange = useChange();
  const over = (
    keep: (config: Config) => boolean,
    onChange: (updates: schematic.SetChangedArgs[]) => void = handleChange,
  ): MultiEdit.Selection<Config> =>
    MultiEdit.selection({
      configs: filter(configs, keep),
      fields: Category.FIELDS,
      onChange,
    });
  const selection = over(() => true);
  const fallbackOf = (field: Schematic.MainColorField, config: Config) =>
    field === "color"
      ? Schematic.Node.Form.defaultFallback(theme)
      : Schematic.colorFallback(field, config.variant, theme, seriesColors);

  const mainColors = Schematic.MAIN_COLOR_FIELDS.map((field) => ({
    field,
    of: (onChange?: (updates: schematic.SetChangedArgs[]) => void) =>
      over((c) => Category.mainColorOf(c) === field, onChange),
  })).filter(({ field, of }) => of().has(field));
  // One pick writes the main color of each element, as one edit.
  const handleMainColor = (value?: color.Ref): void => {
    const updates: schematic.SetChangedArgs[] = [];
    mainColors.forEach(({ field, of }) =>
      of((u) => updates.push(...u)).setColor(field, value),
    );
    handleChange(updates);
  };
  // Kinds differ in their Auto color, so elements all on Auto share one fallback and
  // read as Auto, not Mixed.
  const mainValues = mainColors
    .flatMap(({ field, of }) => of().colors(field, (c) => fallbackOf(field, c)))
    .map((v, _, all) => ({ ...v, fallback: all[0].fallback }));
  const secondary = SECONDARY_COLORS.map(([field, label]) => ({
    field,
    label,
    sel: over((c) => Category.mainColorOf(c) !== field),
  })).filter(({ field, sel }) => sel.has(field));
  const refs = colorRefsOf(configs);
  const hasColors = mainColors.length > 0 || secondary.length > 0 || refs.length > 0;
  const colored = [...configs.values()].filter(colorsOf).length;

  // Line parts and junctions draw their own ends, so the field skips them.
  const joined = over(
    (c) =>
      (c.variant === "tank" || c.variant === "symbol") &&
      Schematic.Node.routingOf(c) === "around",
  );
  const ends = joined.values("ends");
  const scales = selection.values("scale").map((s) => s ?? 1);
  const scale = MultiEdit.common(scales);
  const lines = linesOf(configs);

  return (
    <Form.Sections x>
      {hasColors && (
        <MultiEdit.ColorsSection actions={<Reach count={colored} total={total} />}>
          {mainColors.length > 0 && (
            <MultiEdit.ColorField
              label="Color"
              values={mainValues}
              onChange={handleMainColor}
            />
          )}
          {secondary.map(({ field, label, sel }) => (
            <MultiEdit.ColorField
              key={field}
              label={label}
              values={sel.colors(field, (c) => fallbackOf(field, c))}
              onChange={(c) => sel.setColor(field, c)}
            />
          ))}
          <MultiEdit.SelectionColors refs={refs} onChange={selection.setColors} />
        </MultiEdit.ColorsSection>
      )}
      {scales.length > 0 && (
        <Form.Section
          title="Symbol size"
          actions={<Reach count={scales.length} total={total} />}
        >
          <Input.Item label="Scale" align="start" padHelpText={false}>
            <Input.Numeric
              bounds={SCALE_BOUNDS}
              endContent="%"
              value={scale == null ? undefined : Math.round(scale * 100)}
              placeholder="Mixed"
              onChange={(v) => selection.set("scale", parseFloat((v / 100).toFixed(2)))}
            />
          </Input.Item>
        </Form.Section>
      )}
      {ends.length > 0 && (
        <Form.Section
          title="Pipe ends"
          actions={<Reach count={ends.length} total={total} />}
        >
          <Input.Item label="Ends" align="start" padHelpText={false}>
            <Schematic.Ends.Select
              value={ends[0]}
              inherits
              mixed={ends.some((e) => e !== ends[0])}
              onChange={(v) => joined.set("ends", v)}
            />
          </Input.Item>
        </Form.Section>
      )}
      {lines.size > 0 && (
        <LineStyleSection
          configs={lines}
          onChange={handleChange}
          note={<Reach count={lines.size} total={total} />}
        />
      )}
    </Form.Sections>
  );
};
