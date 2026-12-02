// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  Color,
  Direction,
  type Properties as PProperties,
  Schematic,
} from "@synnaxlabs/pluto";
import { deep, type direction, type text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { removeShielded, useArrange } from "@/feature/schematic/toolbar/arrange";
import { COLOR_FIELDS } from "@/feature/schematic/toolbar/colorFields";
import { LineSections } from "@/feature/schematic/toolbar/LineSections";
import { CSS } from "@/platform/css";
import { Enumeration } from "@/platform/enumeration";
import { MultiEdit } from "@/platform/multiedit";
import { Session } from "@/session";

const path = deep.path<{ variant: Schematic.ElementConfig["variant"] }>();

export const Properties = (): ReactElement => {
  const selected = Session.Schematic.useSelectSelected();
  const configByKey = Schematic.useConfigs({ keys: selected });
  if (selected.length === 0 || configByKey.size === 0)
    return (
      <Text.Text status="disabled" center>
        Select a schematic element to configure its properties
      </Text.Text>
    );
  if (selected.length > 1) return <MultiConfig configByKey={configByKey} />;
  const elKey = selected[0];
  const config = configByKey.get(elKey);
  const symbolKey =
    config != null && Schematic.Node.isConfig(config)
      ? Schematic.Node.symbolKey(config)
      : "";
  // A symbol's form holds that symbol's config, so a change remounts it.
  return <IndividualConfig key={`${elKey}:${symbolKey}`} elKey={elKey} />;
};
Properties.displayName = "PropertiesControls";

interface IndividualConfigProps {
  elKey: string;
}

const IndividualConfig = ({ elKey }: IndividualConfigProps): ReactElement => {
  const schematicKey = Schematic.useKey();
  const sessionDispatch = Session.useDispatch();
  const tab = Session.Schematic.useSelectPropertiesTab({ key: schematicKey });
  const handleTabChange = (tab: PProperties.TabKey) =>
    sessionDispatch(Session.Schematic.setPropertiesTab({ key: schematicKey, tab }));
  const { form } = Schematic.useConfigForm({ elKey });
  const variant = Form.useFieldValue(path.variant, { ctx: form });
  const C = Schematic.ELEMENT_REGISTRY[variant];
  const formProps: Schematic.Node.FormProps = {
    schematicKey,
    tab,
    onTabChange: handleTabChange,
  };
  return (
    <Flex.Box className={CSS.BE("schematic", "properties")} y>
      <Form.Form<typeof Schematic.elementConfigZ> {...form}>
        <Enumeration.CreatePromptProvider>
          <C.Form key={elKey} {...formProps} />
        </Enumeration.CreatePromptProvider>
      </Form.Form>
    </Flex.Box>
  );
};

const FIELDS = MultiEdit.fieldsByVariant(schematic.ELEMENT_CONFIG_SCHEMAS);

const SCALE_BOUNDS = { lower: 5, upper: 1000 };

interface MultiElementPropertiesProps {
  configByKey: Map<string, Schematic.ElementConfig>;
}

const MultiConfig = ({ configByKey }: MultiElementPropertiesProps): ReactElement => {
  const selected = Session.Schematic.useSelectSelected();
  const dispatch = Schematic.useSingleDispatch();
  const parentOf = Schematic.useParentOf();
  const theme = Theming.use();
  const seriesColors = Color.useSeriesValues();
  const {
    movable,
    rotatable,
    handleAlignToLocation,
    handleAlignAlongDirection,
    handleDistribute,
    handleRotateIndividual,
    handleRotateGroup,
  } = useArrange(selected);
  // The selection closure includes group configs, so shielding sees locked flags.
  const editableByKey = removeShielded(configByKey, parentOf);
  const symbolsByKey = new Map<string, Schematic.Node.Config>();
  const linesByKey = new Map<string, Schematic.Edge.Config>();
  editableByKey.forEach((cfg, key) => {
    if (Schematic.Node.isConfig(cfg)) symbolsByKey.set(key, cfg);
    else if (Schematic.Edge.isConfig(cfg)) linesByKey.set(key, cfg);
  });

  let firstNodeLabel: Schematic.Node.Label.Config | undefined;
  for (const cfg of symbolsByKey.values()) {
    if (!("label" in cfg)) continue;
    firstNodeLabel = cfg.label;
    if (firstNodeLabel != null) break;
  }

  const handleChange = (updates: schematic.SetChangedArgs[]): void =>
    dispatch(updates.flatMap(schematic.setChanged));

  const selection = MultiEdit.selection({
    configs: editableByKey,
    fields: FIELDS,
    onChange: handleChange,
  });

  const selectionRefs = Array.from(editableByKey).flatMap(([key, cfg]) =>
    MultiEdit.colorRefs(key, cfg, COLOR_FIELDS),
  );

  const handleLabelProp = <K extends keyof Schematic.Node.Label.Config>(
    key: K,
    value: Schematic.Node.Label.Config[K],
  ): void => {
    const updates: schematic.SetChangedArgs[] = [];
    symbolsByKey.forEach((base, elKey) => {
      if (!("label" in base) || base.label == null) return;
      const label = { ...base.label, [key]: value };
      updates.push({ key: elKey, base, next: { ...base, label } });
    });
    const actions = updates.flatMap(schematic.setChanged);
    if (actions.length > 0) dispatch(actions);
  };

  const hasStroke = selection.has("strokeColor");
  const hasFill = selection.has("fillColor");
  const hasText = selection.has("textColor");
  const hasColor = selection.has("color");
  const hasColors =
    hasStroke || hasFill || hasText || hasColor || selectionRefs.length > 0;

  // Group boxes have no properties, so a locked group with its members has nothing to
  // edit until it unlocks.
  const groupsOnly = [...editableByKey.values()].every(
    (cfg) => cfg.variant === Schematic.Node.GroupBox.VARIANT,
  );
  if (groupsOnly && movable.length < 2)
    return (
      <Text.Text status="disabled" center>
        Unlock the group to edit its members.
      </Text.Text>
    );

  return (
    <Form.Sections x>
      {(movable.length >= 2 || rotatable) && (
        <Form.Section title="Arrange">
          {movable.length >= 2 && (
            <Input.Item label="Align">
              <Flex.Box x>
                <Button.Button
                  tooltip="Align symbols vertically"
                  onClick={() => handleAlignAlongDirection("x")}
                >
                  <Icon.Align.YCenter />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols horizontally"
                  onClick={() => handleAlignAlongDirection("y")}
                >
                  <Icon.Align.XCenter />
                </Button.Button>
                <Divider.Divider direction="y" />
                <Button.Button
                  tooltip="Align symbols left"
                  onClick={() => handleAlignToLocation("left")}
                >
                  <Icon.Align.Left />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols top"
                  onClick={() => handleAlignToLocation("top")}
                >
                  <Icon.Align.Top />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols bottom"
                  onClick={() => handleAlignToLocation("bottom")}
                >
                  <Icon.Align.Bottom />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols right"
                  onClick={() => handleAlignToLocation("right")}
                >
                  <Icon.Align.Right />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
          {movable.length >= 3 && (
            <Input.Item label="Spacing">
              <Flex.Box x>
                <Button.Button
                  tooltip="Distribute symbol spacing horizontally"
                  onClick={() => handleDistribute("x")}
                >
                  <Icon.Distribute.X />
                </Button.Button>
                <Button.Button
                  tooltip="Distribute symbol spacing vertically"
                  onClick={() => handleDistribute("y")}
                >
                  <Icon.Distribute.Y />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
          {rotatable && (
            <Input.Item label="Rotate">
              <Flex.Box x>
                <Button.Button
                  tooltip="Rotate symbols clockwise"
                  onClick={() => handleRotateIndividual("clockwise")}
                >
                  <Icon.RotateGroup.CW />
                </Button.Button>
                <Button.Button
                  tooltip="Rotate symbols counterclockwise"
                  onClick={() => handleRotateIndividual("counterclockwise")}
                >
                  <Icon.RotateGroup.CCW />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
          {movable.length >= 2 && (
            <Input.Item label="Rotate selection">
              <Flex.Box x>
                <Button.Button
                  tooltip="Rotate selection clockwise"
                  onClick={() => handleRotateGroup("clockwise")}
                >
                  <Icon.RotateAroundCenter.CW />
                </Button.Button>
                <Button.Button
                  tooltip="Rotate selection counterclockwise"
                  onClick={() => handleRotateGroup("counterclockwise")}
                >
                  <Icon.RotateAroundCenter.CCW />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
        </Form.Section>
      )}
      {hasColors && (
        <MultiEdit.ColorsSection>
          {hasStroke && (
            <MultiEdit.ColorField
              label="Stroke"
              values={selection.colors("strokeColor", (c) =>
                Schematic.colorFallback("strokeColor", c.variant, theme, seriesColors),
              )}
              onChange={(c) => selection.setColor("strokeColor", c)}
            />
          )}
          {hasFill && (
            <MultiEdit.ColorField
              label="Fill"
              values={selection.colors("fillColor", (c) =>
                Schematic.colorFallback("fillColor", c.variant, theme, seriesColors),
              )}
              onChange={(c) => selection.setColor("fillColor", c)}
            />
          )}
          {hasText && (
            <MultiEdit.ColorField
              label="Text"
              values={selection.colors("textColor", (c) =>
                Schematic.colorFallback("textColor", c.variant, theme, seriesColors),
              )}
              onChange={(c) => selection.setColor("textColor", c)}
            />
          )}
          {hasColor && (
            <MultiEdit.ColorField
              label="Color"
              values={selection.colors("color", () =>
                Schematic.Node.Form.defaultFallback(theme),
              )}
              onChange={(c) => selection.setColor("color", c)}
            />
          )}
          <MultiEdit.SelectionColors
            refs={selectionRefs}
            onChange={selection.setColors}
          />
        </MultiEdit.ColorsSection>
      )}
      {firstNodeLabel != null && (
        <Form.Section title="Label">
          <Input.Item label="Wrap width">
            <Input.Numeric
              value={firstNodeLabel.maxInlineSize}
              onChange={(v) => handleLabelProp("maxInlineSize", v)}
              endContent="px"
              bounds={Schematic.Node.Label.WRAP_WIDTH_BOUNDS}
              integer
              dragScale={Schematic.Node.Label.WRAP_WIDTH_DRAG_SCALE}
            />
          </Input.Item>
          <Input.Item label="Size">
            <Select.Text.Level
              value={firstNodeLabel.level}
              onChange={(v: text.Level) => handleLabelProp("level", v)}
            />
          </Input.Item>
          <Input.Item label="Alignment">
            <Select.Flex.Alignment
              value={firstNodeLabel.align}
              onChange={(v: Flex.Alignment) => handleLabelProp("align", v)}
            />
          </Input.Item>
          <Input.Item label="Direction">
            <Direction.Select
              value={firstNodeLabel.direction}
              onChange={(v: direction.Direction) => handleLabelProp("direction", v)}
              yDirection="down"
            />
          </Input.Item>
          <Input.Item label="Position">
            <Schematic.Node.Orientation.Select
              value={{ inner: "top", outer: firstNodeLabel.orientation }}
              onChange={(v) =>
                v.outer !== "center" && handleLabelProp("orientation", v.outer)
              }
              hideInner
            />
          </Input.Item>
        </Form.Section>
      )}
      {selection.has("scale") && (
        <Form.Section title="Symbol size">
          <Input.Item label="Scale" align="start" padHelpText={false}>
            <Input.Numeric
              bounds={SCALE_BOUNDS}
              endContent="%"
              value={Math.round((selection.first("scale") ?? 1) * 100)}
              onChange={(v) => selection.set("scale", parseFloat((v / 100).toFixed(2)))}
            />
          </Input.Item>
        </Form.Section>
      )}
      {selection.has("stalenessTimeout") && (
        <MultiEdit.StalenessSection
          timeout={selection.first("stalenessTimeout")}
          onTimeoutChange={(v) => selection.set("stalenessTimeout", v)}
        />
      )}
      {selection.has("precision") && (
        <MultiEdit.NumberFormatSection
          notation={selection.first("notation")}
          precision={selection.first("precision")}
          onNotationChange={(v) => selection.set("notation", v)}
          onPrecisionChange={(v) => selection.set("precision", v)}
        />
      )}
      {selection.has("control") && (
        <Form.Section title="Control">
          <Input.Item label="Control chip" align="start" padHelpText={false}>
            <Input.Switch
              value={selection.first("control")?.hidden !== true}
              onChange={(v) =>
                selection.update("control", (c) =>
                  schematic.controlStateConfigZ.parse({ ...c, hidden: !v }),
                )
              }
            />
          </Input.Item>
        </Form.Section>
      )}
      {linesByKey.size > 0 && (
        <LineSections configs={linesByKey} onChange={handleChange} />
      )}
    </Form.Sections>
  );
};
