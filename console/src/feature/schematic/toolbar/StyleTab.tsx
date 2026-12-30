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
import { Color, Schematic, Text } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import { linesOf, LineStyleSection } from "@/feature/schematic/toolbar/LineSections";
import { declaresTab, type TabProps, useChange } from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

type Config = Schematic.ElementConfig;

const SECONDARY_COLORS: Array<[Schematic.MainColorField, string]> = [
  ["strokeColor", "Stroke"],
  ["fillColor", "Fill"],
];

interface Texted {
  key: string;
  config: Extract<Config, Text.Item>;
}

const textedOf = (configs: Map<string, Config>): Texted[] =>
  [...configs].flatMap(([key, config]) =>
    "textStyle" in config ? [{ key, config }] : [],
  );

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

interface GridValve {
  key: string;
  config: schematic.SymbolNodeConfig;
  /** The built-in name that the node draws. */
  name: string;
  pair: Schematic.Node.Valves.Pair;
}

const gridValvesOf = (configs: Map<string, Config>): GridValve[] =>
  [...configs].flatMap(([key, config]) => {
    if (config.variant !== "symbol" || config.spec.type !== "builtin") return [];
    const { name } = config.spec;
    const pair = Schematic.Node.Valves.pairOf(name);
    return pair == null ? [] : [{ key, config, name, pair }];
  });

interface Container {
  key: string;
  config: Schematic.Node.GroupBox.Container;
}

const containersOf = (configs: Map<string, Config>): Container[] =>
  [...configs].flatMap(([key, config]) =>
    Schematic.Node.GroupBox.isContainer(config) ? [{ key, config }] : [],
  );

/**
 * outerContainerOf returns the one container of the selection that no other container
 * of it holds, as a click on a container selects the containers inside it too. It
 * returns null when the selection holds no container, or two side by side.
 */
const outerContainerOf = (
  configs: Map<string, Config>,
  parentOf: ReadonlyMap<string, string>,
): Container | null => {
  const containers = containersOf(configs);
  const keys = new Set(containers.map(({ key }) => key));
  const outer = containers.filter(
    ({ key }) =>
      !Schematic.Node.GroupBox.ancestorsOf(key, parentOf).some((p) => keys.has(p)),
  );
  return outer.length === 1 ? outer[0] : null;
};

/** @returns whether the Style tab has a field for any of the configs. */
export const hasStyle = (
  configs: Map<string, Config>,
  parentOf: ReadonlyMap<string, string>,
): boolean =>
  declaresTab(configs, "style") ||
  linesOf(configs).size > 0 ||
  outerContainerOf(configs, parentOf) != null;

/**
 * The wall of a container, the valve parts, the colors, the text, the symbol size, the
 * pipe ends, and the line style of several elements. The wall shows when one container
 * of the selection holds the others. One Color field sets the main color of each
 * element. Stroke, Fill, and the color of the text show for the elements where they are
 * not the main color.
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
  const resolveText = Text.useResolve();
  const fallbackOf = (field: Schematic.MainColorField, config: Config) => {
    if (field === "color") return Schematic.Node.Form.defaultFallback(theme);
    const styleColor =
      field === "textColor" && "textStyle" in config
        ? resolveText(config.textStyle).color
        : undefined;
    return (
      styleColor ?? Schematic.colorFallback(field, config.variant, theme, seriesColors)
    );
  };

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
  const colorConfigs = filter(configs, (c) => c.variant !== "vacuum");
  const secondary = SECONDARY_COLORS.map(([field, label]) => ({
    field,
    label,
    sel: over((c) => c.variant !== "vacuum" && Category.mainColorOf(c) !== field),
  })).filter(({ field, sel }) => sel.has(field));
  const refs = colorRefsOf(colorConfigs);
  const hasColors = mainColors.length > 0 || secondary.length > 0 || refs.length > 0;
  const colored = [...colorConfigs.values()].filter(colorsOf).length;

  const joined = over(
    (c) =>
      (c.variant === "tank" || c.variant === "symbol") && Schematic.Node.takesEnds(c),
  );
  const ends = joined.values("ends");
  const fitted = Schematic.Node.Coil.useFitted();
  const scalable = [...configs].flatMap(([key, base]) =>
    "scale" in base && Schematic.takesStyle(base, "scale", fitted.has(key))
      ? [{ key, base }]
      : [],
  );
  const scale = MultiEdit.common(scalable.map(({ base }) => base.scale));
  const handleScale = (percent: number): void => {
    const value = parseFloat((percent / 100).toFixed(2));
    handleChange(
      scalable.map(({ key, base }) => ({
        key,
        base,
        next: { ...base, scale: Schematic.Node.clampScale(base, value) },
      })),
    );
  };
  const texted = textedOf(configs);
  // The main Color field sets the text color where it is the main color.
  const textColored = texted.filter(
    ({ config }) => Category.mainColorOf(config) !== "textColor",
  );
  const textFieldProps = (items: Texted[]): MultiEdit.TextFieldsProps => ({
    values: items.map(({ config }) => ({
      ...config,
      fallback: Schematic.colorFallback(
        "textColor",
        config.variant,
        theme,
        seriesColors,
      ),
    })),
    onChange: (edit) =>
      handleChange(
        items.map(({ key, config }) => ({ key, base: config, next: edit(config) })),
      ),
  });
  const lines = linesOf(configs);
  const valves = gridValvesOf(configs);
  const changeSymbol = Schematic.useChangeSymbol();
  const parentOf = Schematic.useParentOf();
  const container = outerContainerOf(configs, parentOf);
  const handleWall = ({ key, config }: Container, wall: schematic.Wall): void =>
    handleChange([{ key, base: config, next: { ...config, wall } }]);
  // A pick sets one part of each valve, and each keeps its other part.
  const handleValve = (change: Partial<Schematic.Node.Valves.Pair>): void =>
    changeSymbol(
      valves.map(({ key, name }) => ({
        key,
        input: {
          variant: "symbol",
          spec: { type: "builtin", name: Schematic.Node.Valves.pick(name, change) },
        },
      })),
    );

  return (
    <Form.Sections x>
      {container != null && (
        <Form.Section title="Container">
          <Schematic.Node.GroupBox.WallFields
            key={container.key}
            value={container.config.wall}
            onChange={(wall) => handleWall(container, wall)}
          />
        </Form.Section>
      )}
      <Schematic.Node.DimensionFields
        configs={configs}
        onChange={handleChange}
        reach={(count) => <MultiEdit.Reach count={count} total={total} />}
      />
      {valves.length > 0 && (
        <Form.Section
          title="Valve"
          actions={<MultiEdit.Reach count={valves.length} total={total} />}
        >
          <Schematic.Node.Valves.Fields
            pairs={valves.map((v) => v.pair)}
            onChange={handleValve}
          />
        </Form.Section>
      )}
      {hasColors && (
        <MultiEdit.ColorsSection
          actions={<MultiEdit.Reach count={colored} total={total} />}
        >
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
      {texted.length > 0 && (
        <Form.Section
          title="Text"
          actions={<MultiEdit.Reach count={texted.length} total={total} />}
        >
          <MultiEdit.TextStyleField {...textFieldProps(texted)} />
          {textColored.length > 0 && (
            <MultiEdit.TextColorField {...textFieldProps(textColored)} />
          )}
        </Form.Section>
      )}
      {scalable.length > 0 && (
        <Form.Section
          title="Symbol size"
          actions={<MultiEdit.Reach count={scalable.length} total={total} />}
        >
          <Input.Item label="Scale" align="start" padHelpText={false}>
            <Input.Numeric
              bounds={Schematic.Node.scaleBounds(scalable.map(({ base }) => base))}
              endContent="%"
              value={scale == null ? undefined : Math.round(scale * 100)}
              placeholder="Mixed"
              onChange={handleScale}
            />
          </Input.Item>
        </Form.Section>
      )}
      {ends.length > 0 && (
        <Form.Section
          title="Pipe ends"
          actions={<MultiEdit.Reach count={ends.length} total={total} />}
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
      {lines.size > 0 && <LineStyleSection configs={lines} total={total} />}
    </Form.Sections>
  );
};
