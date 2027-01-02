// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/tank/Form.css";

import type { schematic } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { bounds, deep, location, primitive, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Ends } from "@/schematic/ends";
import { Form } from "@/schematic/node/common/form";
import { Gauge } from "@/schematic/node/common/gauge";
import type { FormProps } from "@/schematic/node/spec";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Coil } from "@/schematic/node/vessels/coil";
import { autoLevelColor } from "@/schematic/node/vessels/tank/level";
import { turned, vesselBox } from "@/schematic/node/vessels/tank/shape";
import { fit, offered } from "@/schematic/node/vessels/tank/supports";
import { Properties } from "@/vis/properties";
import { Readout } from "@/vis/readout";

const path = deep.path<schematic.TankNodeConfig>();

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
  <Select.Item<SupportsKey> itemKey={NO_SUPPORTS} textValue="No supports">
    <Icon.None />
    No supports
  </Select.Item>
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

const SideField = (): ReactElement => (
  <Base.Field<location.X> path={path.scaleSide} label="Scale side" padHelpText={false}>
    {({ value, onChange }) => (
      <Select.Buttons value={value} onChange={onChange}>
        {location.X_LOCATIONS.map((side) => (
          <Select.Item key={side} itemKey={side}>
            {strings.capitalize(side)}
          </Select.Item>
        ))}
      </Select.Buttons>
    )}
  </Base.Field>
);

const IndicatorFields = (): ReactElement => (
  <>
    <Base.SwitchField path={path.readoutVisible} label="Readout" padHelpText={false} />
    <Base.SwitchField path={path.scaleVisible} label="Scale" padHelpText={false} />
    {Base.useFieldValue(path.scaleVisible) && (
      <>
        <SideField />
        <Form.NegatedSwitchField
          path={path.ticksHidden}
          label="Scale numbers"
          padHelpText={false}
        />
      </>
    )}
  </>
);

interface DisplaySectionProps {
  /** Whether the tank can show a readout and a scale. */
  indicates: boolean;
}

/** DisplaySection picks what a tank shows of its level. */
const DisplaySection = ({ indicates }: DisplaySectionProps): ReactElement => (
  <Base.Section title="Display">
    <Form.NegatedSwitchField path={path.levelHidden} label="Fill" padHelpText={false} />
    {indicates && <IndicatorFields />}
  </Base.Section>
);

const LevelField = (): ReactElement => {
  const strokeColor =
    Base.useFieldValue(path.strokeColor, { optional: true }) ?? undefined;
  const [stroke] = Color.useValues([strokeColor]);
  return (
    <Form.ColorField
      path={path.levelColor}
      label="Level"
      fallback={(t) => autoLevelColor(t, stroke)}
    />
  );
};

export const TankForm = ({
  nodeKey,
  accessories,
  places,
  tab,
  onTabChange,
}: FormProps): ReactElement => {
  const hasCoil = Accessories.useHasCoil(nodeKey);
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
  const reads = primitive.isNonZero(Base.useFieldValue(path.channel));
  const readoutVisible = Base.useFieldValue(path.readoutVisible);
  const scaleVisible = Base.useFieldValue(path.scaleVisible);
  // A jacket is behind its tank, so it shows no readout and no scale.
  const indicates = reads && !jacket;
  const tabs: Properties.TabKey[] = ["style", "label", "telemetry"];
  if (indicates && (readoutVisible || scaleVisible)) tabs.push("redline");
  return (
    <Properties.Tabs tabs={tabs} tab={tab} onTabChange={onTabChange}>
      <Tabs.Content itemKey="style">
        <Base.Sections x>
          {reads && <DisplaySection indicates={indicates} />}
          <Base.Section title="Appearance">
            <Form.ColorField path={path.strokeColor} label="Stroke" />
            <Form.FillField />
            {reads && <LevelField />}
            {!jacket && <VesselFields />}
            <Form.EndsField />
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
                inputProps={sizeProps(Coil.minTankWidth(shape))}
              />
              <Base.NumericField
                path={path.dimensions.height}
                label="Height"
                inputProps={sizeProps(Coil.MIN_TANK_HEIGHT)}
              />
            </Base.Section>
          )}
          {!jacket && accessories}
          <NozzlesSection />
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="label">
        <Base.Sections x>
          <Form.LabelSection places={places} />
        </Base.Sections>
      </Tabs.Content>
      <Tabs.Content itemKey="telemetry">
        <Gauge.TelemForm targetVisible={indicates && scaleVisible} />
      </Tabs.Content>
      <Tabs.Content itemKey="redline">
        <Readout.RedlineForm path={path.redline} />
      </Tabs.Content>
    </Properties.Tabs>
  );
};
