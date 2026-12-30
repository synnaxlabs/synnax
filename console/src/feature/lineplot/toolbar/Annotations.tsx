// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, lineplot } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List as PList } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Color, LinePlot } from "@synnaxlabs/pluto";
import { bounds, type closedBounds, id } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import { useDispatch } from "react-redux";

import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Session } from "@/session";

// An auto axis stores no bounds, so a new rule starts at 0.
const midpoint = (b?: closedBounds.ClosedBounds): number =>
  b == null ? 0 : bounds.mean(b);

interface EmptyContentProps {
  onCreateRule: () => void;
}

const EmptyContent = ({ onCreateRule }: EmptyContentProps): ReactElement => (
  <Empty.Action message="No rules" action="Create rule" onClick={onCreateRule} />
);

interface ListItemProps extends PList.ItemProps<string> {}

const ListItem = (props: ListItemProps): ReactElement | null => {
  const { itemKey } = props;
  const entry = LinePlot.useRule({ ruleKey: itemKey });
  const dispatch = LinePlot.useSingleDispatch();
  const handleChangeLabel = (label: string): void =>
    dispatch(lineplot.setRuleLabel({ key: itemKey, label }));
  return (
    <Select.Item
      {...props}
      className={CSS.BE("line-plot", "toolbar", "annotations-item")}
      align="center"
      full="x"
      square={false}
    >
      <Text.Editable
        value={entry.label}
        overflow="fade"
        color={10}
        weight={500}
        onChange={handleChangeLabel}
      />
    </Select.Item>
  );
};

interface ListProps {
  rules: LinePlot.DerivedRule[];
  selected: string[];
  onChange: (keys: string[]) => void;
  onCreate: () => void;
  onRemoveAnnotations: (keys: string[]) => void;
}

const List = ({
  selected,
  onChange,
  rules,
  onCreate,
  onRemoveAnnotations,
}: ListProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  const { data } = PList.useStaticData<string, LinePlot.DerivedRule>({ data: rules });
  return (
    <Flex.Box
      x
      pack
      className={CSS.BE("line-plot", "toolbar", "annotations-list")}
      align="start"
    >
      <Flex.Box className={CSS.BE("line-plot", "toolbar", "annotations-add")}>
        <Button.Button
          tooltip="Create rule"
          onClick={onCreate}
          size="small"
          variant="filled"
        >
          <Icon.Add />
        </Button.Button>
      </Flex.Box>
      <Divider.Divider y />
      <Select.Frame<string, LinePlot.DerivedRule>
        multiple
        data={data}
        value={selected}
        onChange={onChange}
        replaceOnSingle
        allowNone={false}
      >
        <Menu.ContextMenu
          menu={({ keys }) => (
            <ContextMenu.Menu>
              <ContextMenu.DeleteItem onClick={() => onRemoveAnnotations(keys)} />
              <Menu.Divider />
              <ContextMenu.ReloadConsoleItem />
            </ContextMenu.Menu>
          )}
          {...menuProps}
        >
          <PList.Scroll onContextMenu={menuProps.open} grow>
            <PList.Items<string, LinePlot.DerivedRule>>
              {({ key, ...rest }) => <ListItem key={key} {...rest} />}
            </PList.Items>
          </PList.Scroll>
        </Menu.ContextMenu>
      </Select.Frame>
    </Flex.Box>
  );
};

const LINE_WIDTH_BOUNDS: bounds.Bounds = { lower: 1, upper: 10 };
const LINE_DASH_BOUNDS: bounds.Bounds = { lower: 0, upper: 50 };

const SelectAxis = (props: Select.ButtonsProps<lineplot.AxisKey>): ReactElement => (
  <Select.Buttons {...props}>
    <Select.Item itemKey="y1">Y1</Select.Item>
    <Select.Item itemKey="y2">Y2</Select.Item>
  </Select.Buttons>
);

interface DetailsProps {
  ruleKey: string;
}

const Details = ({ ruleKey }: DetailsProps): ReactElement | null => {
  const rule = LinePlot.useRule({ ruleKey });
  const axes = LinePlot.useAxes();
  const axisUnits = LinePlot.useAxesUnits();
  const units = axisUnits[rule.axis];
  const dispatch = LinePlot.useSingleDispatch();

  const handleChangeLabel = (label: string): void =>
    dispatch(lineplot.setRuleLabel({ key: ruleKey, label }));
  const handleChangeUnits = (units: string): void =>
    dispatch(lineplot.setRuleUnits({ key: ruleKey, units }));
  const handleChangePosition = (position: number): void =>
    dispatch([
      ...LinePlot.pinAxisUnits(rule.axis, units),
      lineplot.setRulePosition({ key: ruleKey, position }),
    ]);
  const handleChangeColor = (v?: color.Ref): void =>
    dispatch(lineplot.setRuleColor({ key: ruleKey, color: v }));
  const handleChangeAxis = (axis: lineplot.AxisKey): void => {
    const position = midpoint(axes[axis].bounds);
    dispatch([
      ...LinePlot.pinAxisUnits(axis, axisUnits[axis]),
      lineplot.setRuleAxis({ key: ruleKey, axis }),
      lineplot.setRulePosition({ key: ruleKey, position }),
    ]);
  };
  const handleChangeLineWidth = (lineWidth: number): void =>
    dispatch(lineplot.setRuleLineWidth({ key: ruleKey, lineWidth }));
  const handleChangeLineDash = (lineDash: number): void =>
    dispatch(lineplot.setRuleLineDash({ key: ruleKey, lineDash }));

  return (
    <Flex.Box y grow className={CSS.BE("line-plot", "toolbar", "annotations-details")}>
      <Flex.Box x wrap>
        <Input.Item label="Label" grow>
          <Input.Text onChange={handleChangeLabel} value={rule.label} />
        </Input.Item>
        {units === "" && (
          <Input.Item label="Units">
            <Input.Text
              onChange={handleChangeUnits}
              value={rule.units}
              className={CSS.BE("line-plot", "toolbar", "annotations-units")}
            />
          </Input.Item>
        )}
        <Input.Item label="Position">
          <Input.Numeric
            onChange={handleChangePosition}
            value={Number(LinePlot.Rule.formatPosition(rule.position))}
            endContent={units === "" ? undefined : units}
            className={CSS.BE("line-plot", "toolbar", "annotations-position")}
          />
        </Input.Item>
        <Input.Item label="Axis">
          <SelectAxis value={rule.axis} onChange={handleChangeAxis} />
        </Input.Item>
      </Flex.Box>
      <Flex.Box x wrap>
        <Input.Item label="Color">
          <Color.Swatch
            value={rule.pickedColor}
            fallback={rule.autoColor}
            onChange={handleChangeColor}
          />
        </Input.Item>
        <Input.Item label="Line width">
          <Input.Numeric
            bounds={LINE_WIDTH_BOUNDS}
            integer
            onChange={handleChangeLineWidth}
            value={rule.lineWidth}
          />
        </Input.Item>
        <Input.Item label="Line dash">
          <Input.Numeric
            bounds={LINE_DASH_BOUNDS}
            integer
            onChange={handleChangeLineDash}
            value={rule.lineDash}
          />
        </Input.Item>
      </Flex.Box>
    </Flex.Box>
  );
};

export const Annotations = (): ReactElement => {
  const key = LinePlot.useKey();
  const axes = LinePlot.useAxes();
  const rules = LinePlot.useRules();
  const axisUnits = LinePlot.useAxesUnits();
  const selectedRuleKeys = Session.LinePlot.useSelectSelectedRules();
  const dispatchSession = useDispatch();
  const dispatch = LinePlot.useSingleDispatch();

  const setSelectedRuleKeys = (ruleKey: string[]): void => {
    dispatchSession(Session.LinePlot.setSelectedRule({ key, ruleKey }));
  };

  const handleCreateRule = (): void => {
    const ruleKey = id.create();
    const axis: lineplot.AxisKey = "y1";
    const position = midpoint(axes[axis].bounds);
    const label = `Rule ${rules.length + 1}`;
    const rule = lineplot.ruleZ.parse({ key: ruleKey, label, axis, position });
    dispatch([
      ...LinePlot.pinAxisUnits(axis, axisUnits[axis]),
      lineplot.setRule({ rule }),
    ]);
    setSelectedRuleKeys([ruleKey]);
  };

  const handleRemoveRules = (keys: string[]): void => {
    dispatch(keys.map((ruleKey) => lineplot.removeRule({ key: ruleKey })));
    const newSelectedRuleKey = rules.find((rule) => !keys.includes(rule.key))?.key;
    setSelectedRuleKeys(newSelectedRuleKey == null ? [] : [newSelectedRuleKey]);
  };

  // The selection is not persisted, so a plot can hold rules with none selected.
  const shownRuleKey =
    selectedRuleKeys.findLast((k) => rules.some((rule) => rule.key === k)) ??
    rules[0]?.key;
  if (shownRuleKey == null) return <EmptyContent onCreateRule={handleCreateRule} />;
  const selected = selectedRuleKeys.includes(shownRuleKey)
    ? selectedRuleKeys
    : [shownRuleKey];
  return (
    <Flex.Box x className={CSS.BE("line-plot", "toolbar", "annotations")} empty>
      <List
        selected={selected}
        onChange={setSelectedRuleKeys}
        rules={rules}
        onCreate={handleCreateRule}
        onRemoveAnnotations={handleRemoveRules}
      />
      <Divider.Divider y />
      <Details ruleKey={shownRuleKey} />
    </Flex.Box>
  );
};
