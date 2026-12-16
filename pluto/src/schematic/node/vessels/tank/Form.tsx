// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/tank/Form.css";

import type { schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { bounds, deep, type location, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { useHasCoil } from "@/schematic/assembly/coilHosts";
import { COIL_MIN_HEIGHT, coilMinWidth } from "@/schematic/assembly/geometry";
import { Ends } from "@/schematic/ends";
import { Border } from "@/schematic/node/common/border";
import { Form } from "@/schematic/node/common/form";
import { Label } from "@/schematic/node/common/label";
import { Orientation } from "@/schematic/node/common/orientation";
import { Scale } from "@/schematic/node/common/scale";
import type { FormProps as NodeFormProps } from "@/schematic/node/spec";
import { turned, vesselBox } from "@/schematic/node/vessels/tank/shape";
import { fit, offered } from "@/schematic/node/vessels/tank/supports";
import { Properties } from "@/vis/properties";

const path = deep.path<schematic.TankNodeConfig>();
const boxPath = deep.path<schematic.BoxNodeConfig>();

const BoxBorderRadiusNumeric = ({
  value,
  onChange,
}: Input.Control<number | undefined>): ReactElement => (
  <Input.Numeric
    value={value ?? Border.DEFAULT_BOX_RADIUS}
    onChange={onChange}
    {...Form.DIMENSIONS_INPUT_PROPS}
  />
);

const BoxBorderRadiusInput = Component.renderProp(BoxBorderRadiusNumeric);

const SHAPES: Record<schematic.VesselShape, string> = {
  vertical: "Vertical",
  horizontal: "Horizontal",
  sphere: "Sphere",
};

const HEADS: Record<schematic.VesselHeads, string> = {
  flat: "Flat",
  dished: "Dished",
  round: "Round",
  cone: "Cone",
};

const SUPPORTS: Record<schematic.VesselSupports, string> = {
  legs: "Legs",
  skirt: "Skirt",
  saddles: "Saddles",
  lugs: "Lugs",
};

/** NO_SUPPORTS is the key of the supports option that stands the tank on nothing,
 * which reads as absent supports. */
const NO_SUPPORTS = "none";

type SupportsKey = schematic.VesselSupports | typeof NO_SUPPORTS;

// NO_SUPPORTS_ITEM is pinned under the list, as the empty option of every select is.
const NO_SUPPORTS_ITEM = (
  <>
    <Menu.Divider />
    <Select.Item<SupportsKey> itemKey={NO_SUPPORTS} textValue="No supports">
      <Icon.None />
      No supports
    </Select.Item>
  </>
);

/** CORNERS is the key of the heads option that draws corners from the border radius,
 * which reads as absent heads. */
const CORNERS = "corners";

type HeadsKey = schematic.VesselHeads | typeof CORNERS;

/**
 * ShapeField picks how the tank stands. Laying a tank down or standing it up turns its
 * box and its corners a quarter turn, and a sphere squares its box. A tank that lies
 * down draws a cone as dished heads, so it takes dished heads, and the supports take
 * the nearest that the new shape stands on.
 */
const ShapeField = (): ReactElement => {
  const { get, set, batch } = Base.useContext();
  const shape = Base.useFieldValue(path.shape, { optional: true }) ?? "vertical";
  const handleChange = (next: schematic.VesselShape): void => {
    if (next === shape) return;
    const dimensions = get(path.dimensions).value;
    const heads = get(path.heads, { optional: true })?.value;
    const radius = get(path.borderRadius, { optional: true })?.value;
    const supports = get(path.supports, { optional: true })?.value;
    batch(() => {
      set(path.shape, next);
      if (next === "horizontal" && heads === "cone") set(path.heads, "dished");
      if (fit(next, supports) !== supports) set(path.supports, fit(next, supports));
      set(path.dimensions, vesselBox(dimensions, shape, next));
      const nextRadius = turned(radius, shape, next);
      if (nextRadius !== radius) set(path.borderRadius, nextRadius);
    });
  };
  return (
    <Input.Item label="Shape" align="start" padHelpText={false}>
      <Select.Simple<schematic.VesselShape>
        resourceName="shape"
        value={shape}
        onChange={handleChange}
      >
        {(Object.keys(SHAPES) as schematic.VesselShape[]).map((key) => (
          <Select.Item key={key} itemKey={key}>
            {SHAPES[key]}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

/**
 * HeadsField picks how the ends of a standing or lying tank close, or leaves them to
 * the border radius. A tank that lies down has no cone to offer.
 */
const HeadsField = ({ shape }: { shape?: schematic.VesselShape }): ReactElement => {
  const { set } = Base.useContext();
  const heads = Base.useFieldValue(path.heads, { optional: true });
  const offered = (Object.keys(HEADS) as schematic.VesselHeads[]).filter(
    (key) => key !== "cone" || shape !== "horizontal",
  );
  return (
    <Input.Item label="Heads" align="start" padHelpText={false}>
      <Select.Simple<HeadsKey>
        resourceName="heads"
        value={heads ?? CORNERS}
        onChange={(key: HeadsKey) => set(path.heads, key === CORNERS ? undefined : key)}
      >
        <Select.Item itemKey={CORNERS}>Corner radius</Select.Item>
        {offered.map((key) => (
          <Select.Item key={key} itemKey={key}>
            {HEADS[key]}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

/**
 * SupportsField picks what the tank stands or hangs on, from the supports that its
 * shape takes. It shows the supports the tank draws.
 */
const SupportsField = ({ shape }: { shape?: schematic.VesselShape }): ReactElement => {
  const { set } = Base.useContext();
  const supports = Base.useFieldValue(path.supports, { optional: true });
  return (
    <Input.Item label="Supports" align="start" padHelpText={false}>
      <Select.Simple<SupportsKey>
        resourceName="supports"
        value={fit(shape, supports ?? undefined) ?? NO_SUPPORTS}
        onChange={(key: SupportsKey) =>
          set(path.supports, key === NO_SUPPORTS ? undefined : key)
        }
        footer={NO_SUPPORTS_ITEM}
      >
        {offered(shape).map((key) => (
          <Select.Item key={key} itemKey={key}>
            {SUPPORTS[key]}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

/** VesselFields edits the outline of a tank and what it stands on: its shape, its
 * heads, the border radius that draws its corners while it has no heads, and its
 * supports. */
const VesselFields = (): ReactElement => {
  const shape = Base.useFieldValue(path.shape, { optional: true }) ?? undefined;
  const heads = Base.useFieldValue(path.heads, { optional: true });
  const sphere = shape === "sphere";
  return (
    <>
      <ShapeField />
      {!sphere && <HeadsField shape={shape} />}
      {!sphere && heads == null && <Form.RadiusFields path={path.borderRadius} />}
      <SupportsField shape={shape} />
    </>
  );
};

/** EDGES holds the name the Console shows for each side a nozzle leaves from, in the
 * order the nozzles list. */
const EDGES: Record<location.Outer, string> = {
  top: "Top",
  bottom: "Bottom",
  left: "Left",
  right: "Right",
};

const EDGE_ORDER = Object.keys(EDGES) as location.Outer[];

/** nameOf returns the name the Console shows for a nozzle: its side and how far along
 * the side it sits. */
const nameOf = ({ edge, at }: schematic.Nozzle): string =>
  `${EDGES[edge]} ${Math.round(at * 100)}%`;

interface NozzleFieldProps {
  nozzleKey: string;
}

/**
 * NozzleField edits one nozzle: how a pipe joins it, and whether a blind flange keeps
 * it when no pipe holds it. A nozzle that is not blind leaves when no pipe holds it.
 */
const NozzleField = ({ nozzleKey }: NozzleFieldProps): ReactElement | null => {
  const { set } = Base.useContext();
  const nozzles = Base.useFieldValue(path.nozzles, { optional: true });
  const nozzle = nozzles?.[nozzleKey];
  if (nozzle == null) return null;
  // A change sets this nozzle alone, so it keeps a nozzle another editor adds.
  const change = (next: Partial<schematic.Nozzle>): void =>
    set(path.nozzles[nozzleKey], { ...nozzle, ...next });
  return (
    <Input.Item label={nameOf(nozzle)} align="start" padHelpText={false}>
      <Flex.Box x align="center" gap="small">
        <Ends.Select
          className={CSS.BE("tank-form", "ends")}
          value={nozzle.ends}
          inherits
          inherited="Tank default"
          onChange={(ends) => change({ ends })}
        />
        <Text.Text level="small" color={9}>
          Blind
        </Text.Text>
        <Input.Switch value={nozzle.blind} onChange={(blind) => change({ blind })} />
      </Flex.Box>
    </Input.Item>
  );
};

/** NozzlesSection lists the nozzles a tank places, by side and then along it. A tank
 * that places none draws its default points, which hold nothing to edit. */
const NozzlesSection = (): ReactElement | null => {
  const nozzles = Base.useFieldValue(path.nozzles, { optional: true });
  const keys = Object.entries(nozzles ?? {})
    .sort(
      ([, a], [, b]) =>
        EDGE_ORDER.indexOf(a.edge) - EDGE_ORDER.indexOf(b.edge) || a.at - b.at,
    )
    .map(([key]) => key);
  if (keys.length === 0) return null;
  return (
    <Base.Section title="Nozzles">
      {keys.map((key) => (
        <NozzleField key={key} nozzleKey={key} />
      ))}
    </Base.Section>
  );
};

export interface TankFormProps extends NodeFormProps {
  showBorderRadius?: boolean;
  showStrokeWidth?: boolean;
  showFillTab?: boolean;
}

const FillForm = (): ReactElement => {
  const channel = Base.useFieldValue(path.channel);
  return (
    <Base.Sections x>
      <Scale.TelemForm allowNone />
      {primitive.isNonZero(channel) && (
        <>
          <Base.Section title="Display">
            <Scale.DisplayFields>
              <Base.SwitchField
                path={path.caretVisible}
                label="Value"
                padHelpText={false}
              />
              <Base.SwitchField
                path={path.scaleVisible}
                label="Scale"
                padHelpText={false}
              />
            </Scale.DisplayFields>
          </Base.Section>
          <Base.Section title="Appearance">
            <Scale.StyleFields />
          </Base.Section>
        </>
      )}
    </Base.Sections>
  );
};

export const TankForm = ({
  nodeKey,
  accessories,
  tab,
  onTabChange,
  showBorderRadius = false,
  showStrokeWidth = false,
  showFillTab = false,
}: TankFormProps): ReactElement => {
  const hasCoil = useHasCoil(nodeKey);
  const shape = Base.useFieldValue(path.shape, { optional: true }) ?? undefined;
  const sizeProps = (lower: number) =>
    hasCoil
      ? {
          ...Form.DIMENSIONS_INPUT_PROPS,
          bounds: {
            ...bounds.construct(Form.DIMENSIONS_INPUT_PROPS.bounds ?? bounds.INFINITE),
            lower,
          },
        }
      : Form.DIMENSIONS_INPUT_PROPS;
  const jacket = Base.useFieldValue(path.jacketCoverage, { optional: true }) != null;
  const label = (
    <Base.Section title="Label">
      <Label.Form path={path.label} />
      <Orientation.Field path={path} hideInner showOuterCenter label="Position" />
    </Base.Section>
  );
  const appearance = (
    <>
      <Base.Section title="Appearance">
        <Form.ColorField path={path.strokeColor} label="Stroke" />
        <Form.FillField />
        {showBorderRadius ? (
          <Base.Field path={boxPath.borderRadius} label="Border radius">
            {BoxBorderRadiusInput}
          </Base.Field>
        ) : (
          !jacket && <VesselFields />
        )}
        {showStrokeWidth && <Form.StrokeWidthField />}
        {!showBorderRadius && <Form.EndsField />}
      </Base.Section>
      {jacket ? (
        <Base.Section title="Jacket">
          <Base.NumericField
            path={path.jacketCoverage}
            label="Coverage"
            inputProps={{
              bounds: { lower: 10, upper: 100 },
              endContent: "%",
              integer: true,
            }}
          />
        </Base.Section>
      ) : (
        <Base.Section title="Dimensions">
          <Base.NumericField
            path={path.dimensions.width}
            label="Width"
            inputProps={sizeProps(coilMinWidth(shape))}
          />
          <Base.NumericField
            path={path.dimensions.height}
            label="Height"
            inputProps={sizeProps(COIL_MIN_HEIGHT)}
          />
        </Base.Section>
      )}
      {showFillTab && !jacket && accessories}
      {!showBorderRadius && <NozzlesSection />}
    </>
  );
  if (!showFillTab)
    return (
      <Base.Sections x>
        {label}
        {appearance}
      </Base.Sections>
    );
  return (
    <Properties.Tabs
      tabs={["style", "label", "fill"]}
      tab={tab}
      onTabChange={onTabChange}
    >
      <Tabs.Content itemKey="style">
        <Base.Sections x>{appearance}</Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Base.Sections x>{label}</Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="fill">
        <FillForm />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
