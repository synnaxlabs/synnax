// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/segmented/Segmented.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type color, deep } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import type { Variant } from "@/schematic/edge/registry";
import { changeVariant, strokeFallbackOf, VARIANTS } from "@/schematic/edge/variants";
import { Flow } from "@/schematic/flow";
import { Form as NodeForm } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Text as PText } from "@/text";
import { Properties } from "@/vis/properties";
import { Staleness } from "@/vis/staleness";

const path = deep.path<schematic.SegmentedEdgeConfig & { variant: Variant }>();

/** Props for the input of a line's width. */
export const WIDTH_INPUT_PROPS: Partial<Input.NumericProps> = {
  dragScale: { y: 0.1, x: 0.02 },
  bounds: { lower: 1, upper: 20 },
  integer: true,
  endContent: "px",
};

/**
 * Returns a function that gives the color of the name of a line that sets none for it:
 * the stored color of the line. A vacuum line never draws in its stored color.
 */
export const useLabelFallback = (): ((
  line: Pick<schematic.EdgeConfig, "variant" | "strokeColor">,
) => color.Color) => {
  const { colors } = Theming.use();
  const resolve = Color.useResolve();
  return ({ variant, strokeColor }) =>
    (variant === "vacuum" ? undefined : resolve(strokeColor)) ?? colors.gray.l10;
};

const LabelTextFields = (): ReactElement => {
  const fallbackOf = useLabelFallback();
  const variant = Base.useFieldValue(path.variant);
  const strokeColor =
    Base.useFieldValue(path.strokeColor, { optional: true }) ?? undefined;
  return (
    <PText.FormFields
      path={path.label}
      fallback={fallbackOf({ variant, strokeColor })}
    />
  );
};

export interface SelectVariantProps extends Omit<
  Select.SingleSimpleProps<Variant>,
  "children" | "resourceName"
> {}

/** Selects the type of a line. */
export const SelectVariant = (props: SelectVariantProps): ReactElement => (
  <Select.Simple<Variant>
    {...props}
    resourceName="line type"
    className={CSS.BE("schematic-edge-form", "type")}
  >
    {Object.entries(VARIANTS).map(([key, { name }]) => (
      <Select.Item key={key} itemKey={key}>
        {name}
      </Select.Item>
    ))}
  </Select.Simple>
);

export interface RouteSectionProps {
  /** Whether a person drew or dragged any part of the path. Absent when mixed. */
  manual?: boolean;
  /** Called when the person resets the path so that the router draws it. */
  onReset: () => void;
  /** Shown in the header before the reset button. */
  note?: ReactNode;
}

/** Tells whether the router draws the path of one or more lines, and resets it. */
export const RouteSection = ({
  manual,
  onReset,
  note,
}: RouteSectionProps): ReactElement => (
  <Base.Section
    title="Route"
    actions={
      <>
        {note}
        {manual !== false && (
          <Button.Button
            variant="text"
            size="small"
            onClick={onReset}
            tooltip="Let the router draw the path"
          >
            <Icon.Reset />
            Reset
          </Button.Button>
        )}
      </>
    }
  >
    <Input.Item label="Path" padHelpText={false}>
      <Text.Text level="p" className={CSS.BE("schematic-edge-form", "route")}>
        {manual == null ? "Mixed" : manual ? "Manual" : "Automatic"}
      </Text.Text>
    </Input.Item>
  </Base.Section>
);

const Route = (): ReactElement => {
  const { set } = Base.useContext();
  const drawn = Base.useFieldValue(path.bends).length > 0;
  const dragged = Base.useFieldValue(path.segments).length > 0;
  const handleReset = () => {
    set(path.bends, []);
    set(path.segments, []);
  };
  return <RouteSection manual={drawn || dragged} onReset={handleReset} />;
};

const Style = (): ReactElement => {
  const ctx = Base.useContext<typeof schematic.edgeConfigZ>();
  const variant = Base.useFieldValue(path.variant);
  const handleChange = (next: Variant): void => {
    const config = ctx.value();
    Base.setChanged(ctx, path, config, changeVariant(config, next));
  };
  return (
    <Base.Section title="Line style">
      <Input.Item label="Type" padHelpText={false}>
        <SelectVariant value={variant} onChange={handleChange} />
      </Input.Item>
      {variant !== "vacuum" && (
        <NodeForm.ColorField
          path={path.strokeColor}
          label="Color"
          fallback={strokeFallbackOf(variant)}
        />
      )}
      <Base.NumericField
        path={path.strokeWidth}
        label="Width"
        padHelpText={false}
        inputProps={WIDTH_INPUT_PROPS}
      />
    </Base.Section>
  );
};

interface NumberSourceProps {
  state: schematic.symbol.NumberState;
}

const NumberSource = ({ state }: NumberSourceProps): ReactElement => {
  const [binding, onChange] = NodeForm.useBinding(state.key);
  const units = NodeForm.useUnits(binding);
  const channel = binding.source?.type === "channel" ? binding.source.key : undefined;
  const { data: dataType } = Channel.useResultDataType(
    channel == null ? null : { key: channel },
  );
  // On moves the line at its nominal rate, so a state channel needs no nominal.
  const rated = dataType == null || !Flow.showsState(dataType);
  return (
    <Base.Section
      title={state.name}
      actions={rated && <NodeForm.ResetNominal binding={binding} onChange={onChange} />}
    >
      <NodeForm.SourceField binding={binding} onChange={onChange} />
      {rated && (
        <NodeForm.NominalField
          value={binding.bounds?.upper ?? state.bounds.upper}
          units={units}
          onChange={(bounds) => onChange({ bounds })}
        />
      )}
    </Base.Section>
  );
};

interface EnumerationSourceProps {
  state: schematic.symbol.EnumerationState;
}

const EnumerationSource = ({ state }: EnumerationSourceProps): ReactElement => {
  const [binding, onChange] = NodeForm.useBinding(state.key);
  return (
    <Base.Section title={state.name}>
      <NodeForm.SourceField
        binding={binding}
        onChange={onChange}
        enumeration={state.enumeration}
        localDefault={state.default}
      />
    </Base.Section>
  );
};

const Telemetry = (): ReactElement => {
  const { states } = VARIANTS[Base.useFieldValue(path.variant)];
  return (
    <Base.Sections x>
      {states.map((state) =>
        state.type === "number" ? (
          <NumberSource key={state.key} state={state} />
        ) : (
          <EnumerationSource key={state.key} state={state} />
        ),
      )}
      <Base.Section title="Staleness">
        <Staleness.TimeoutField />
      </Base.Section>
    </Base.Sections>
  );
};

export const Form = ({ tab, onTabChange }: Properties.SelectionProps): ReactElement => (
  <Properties.Tabs
    tabs={["style", "label", "telemetry", "arrange"]}
    tab={tab}
    onTabChange={onTabChange}
  >
    <Tabs.Content itemKey="style">
      <Base.Sections x>
        <Style />
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="label">
      <Base.Sections x>
        <Base.Section title="Label">
          <Label.NameField />
          <Label.TextField path={path.label.text} />
          <Label.ShowField path={path.label.hidden} />
          <LabelTextFields />
        </Base.Section>
      </Base.Sections>
    </Tabs.Content>
    <Tabs.Content itemKey="telemetry">
      <Telemetry />
    </Tabs.Content>
    <Tabs.Content itemKey="arrange">
      <Base.Sections x>
        <Route />
      </Base.Sections>
    </Tabs.Content>
  </Properties.Tabs>
);
