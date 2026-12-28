// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/scale/Fields.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { type curve, deep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useState } from "react";

import { CSS } from "@/css";
import { convert } from "@/scale/curve";
import { formPath } from "@/scale/queries";

const CLASS = "scale-fields";

interface CurveProps {
  /** Gives each number its own line, for the stacked sections of another form. */
  stacked?: boolean;
  /** Shown over the points of a table, such as a button that loads them. */
  tableActions?: ReactNode;
}

interface Point {
  reading: number;
  value: number;
}

const pointsOf = ({ preScaled, scaled }: curve.MapCurve): Point[] => [
  { reading: preScaled.lower, value: scaled.lower },
  { reading: preScaled.upper, value: scaled.upper },
];

const same = (a: Point[], b: Point[]): boolean =>
  a.every((p, i) => p.reading === b[i].reading && p.value === b[i].value);

const sorted = (points: Point[]): Point[] =>
  points.toSorted((a, b) => a.reading - b.reading);

const TwoPoints = ({ stacked = false }: CurveProps): ReactElement => {
  const { set } = Form.useContext();
  const path = deep.variant(formPath.curve, "type", "map");
  const { value, status, preview } = Form.useField(path);
  const inputUnit = Form.useFieldValue(formPath.inputUnit);
  const outputUnit = Form.useFieldValue(formPath.outputUnit);
  const stored = pointsOf(value);
  // The scale stores its points in order of reading. The lines keep the order that the
  // user typed them in, so a line never moves under the cursor.
  const [typed, setTyped] = useState(stored);
  const points = same(sorted(typed), stored) ? typed : stored;
  const change = (index: number, next: Partial<Point>): void => {
    const changed = points.map((p, i) => (i === index ? { ...p, ...next } : p));
    setTyped(changed);
    const [a, b] = sorted(changed);
    set(path, {
      type: "map",
      preScaled: { lower: a.reading, upper: b.reading },
      scaled: { lower: a.value, upper: b.value },
    });
  };
  const failed = points[0].reading === points[1].reading;
  return (
    <Input.Item
      label="Points"
      padHelpText={false}
      status={failed || status.variant === "error" ? "error" : undefined}
      helpText={failed ? "The two points must have different readings" : undefined}
    >
      <Flex.Box
        y
        gap="small"
        className={CSS.cls(stacked && CSS.BEM(CLASS, "points", "stacked"))}
      >
        {points.map((point, i) => (
          <Flex.Box key={i} x align="center" gap="small" wrap={stacked}>
            <Input.Numeric
              aria-label={`Reading at point ${i + 1}`}
              value={point.reading}
              onChange={(next) => change(i, { reading: next })}
              endContent={inputUnit}
              showDragHandle={false}
              preview={preview}
              className={CSS.BE(CLASS, "number")}
            />
            <Text.Text color={9} className={CSS.BE(CLASS, "joiner")}>
              =
            </Text.Text>
            <Input.Numeric
              aria-label={`Value at point ${i + 1}`}
              value={point.value}
              onChange={(next) => change(i, { value: next })}
              endContent={outputUnit}
              showDragHandle={false}
              preview={preview}
              className={CSS.BE(CLASS, "number")}
            />
          </Flex.Box>
        ))}
      </Flex.Box>
    </Input.Item>
  );
};

const Linear = ({ stacked = false }: CurveProps): ReactElement => {
  const path = deep.variant(formPath.curve, "type", "linear");
  const inputUnit = Form.useFieldValue(formPath.inputUnit);
  const outputUnit = Form.useFieldValue(formPath.outputUnit);
  const perUnit =
    inputUnit === "" || outputUnit === ""
      ? undefined
      : `${outputUnit} per ${inputUnit}`;
  const fields = (
    <>
      <Form.NumericField
        path={path.slope}
        label="Slope"
        padHelpText={false}
        inputProps={{
          endContent: perUnit,
          showDragHandle: false,
          className: CSS.BE(CLASS, stacked ? "wide" : "slope"),
        }}
      />
      <Form.NumericField
        path={path.offset}
        label="Offset"
        padHelpText={false}
        inputProps={{
          endContent: outputUnit,
          showDragHandle: false,
          className: CSS.BE(CLASS, stacked ? "wide" : "number"),
        }}
      />
    </>
  );
  if (stacked) return fields;
  return (
    <Flex.Box x gap="large">
      {fields}
    </Flex.Box>
  );
};

const nextPoint = (rows: Input.TableCell[][]): Input.TableCell[] => {
  const last = rows.at(-1);
  return last == null ? [0, 0] : [Number(last[0]) + 1, last[1]];
};

const heading = (name: string, unit: string): string =>
  unit === "" ? name : `${name} (${unit})`;

const Table = ({ tableActions }: CurveProps): ReactElement => {
  const path = deep.variant(formPath.curve, "type", "table");
  const { value, onChange, preview } = Form.useField(path.breakpoints);
  const inputUnit = Form.useFieldValue(formPath.inputUnit);
  const outputUnit = Form.useFieldValue(formPath.outputUnit);
  const outOfOrder = value.findIndex(
    ({ preScaled }, i) => i > 0 && preScaled <= value[i - 1].preScaled,
  );
  let reason: string | undefined;
  if (value.length < 2) reason = "A table needs at least two points";
  else if (outOfOrder !== -1)
    reason = "Each reading must be higher than the one before it";
  return (
    <Input.Item
      label="Points"
      padHelpText={false}
      helpText={reason}
      status={reason == null ? undefined : "error"}
      className={CSS.BE(CLASS, "table")}
    >
      <Flex.Box y gap="small">
        {preview !== true && tableActions}
        <div className={CSS.BE(CLASS, "grid")}>
          <Input.Table
            value={value.map(({ preScaled, scaled }) => [preScaled, scaled])}
            onChange={(rows) =>
              onChange(
                rows.map(([r, v]) => ({ preScaled: Number(r), scaled: Number(v) })),
              )
            }
            createRow={nextPoint}
            rowLabel={(i) => (i + 1).toString()}
            cellStatus={({ x, y }) =>
              x === 0 && y === outOfOrder && reason != null
                ? { variant: "error", message: reason }
                : undefined
            }
            resourceName="point"
            preview={preview}
          >
            <Input.TableColumn name={heading("Reading", inputUnit)} />
            <Input.TableColumn name={heading("Value", outputUnit)} />
          </Input.Table>
        </div>
      </Flex.Box>
    </Input.Item>
  );
};

const Polynomial = (): ReactElement => {
  const path = deep.variant(formPath.curve, "type", "polynomial");
  const { value, onChange, status, preview } = Form.useField(path.coeffs);
  return (
    <Input.Item
      label="Coefficients"
      padHelpText={false}
      helpText={
        status.variant === "error"
          ? "A polynomial needs at least one coefficient"
          : undefined
      }
      status={status.variant}
      className={CSS.BE(CLASS, "table")}
    >
      <div className={CSS.BE(CLASS, "grid")}>
        <Input.Table
          value={value.map((c) => [c])}
          onChange={(rows) => onChange(rows.map(([c]) => Number(c)))}
          rowLabel={(i) => `c${i}`}
          resourceName="coefficient"
          preview={preview}
        >
          <Input.TableColumn />
        </Input.Table>
      </div>
    </Input.Item>
  );
};

const CURVES: Record<curve.Type, (props: CurveProps) => ReactElement> = {
  map: TwoPoints,
  linear: Linear,
  table: Table,
  polynomial: Polynomial,
};

const KINDS = (
  <>
    <Select.Item<curve.Type> itemKey="map" textValue="Two points">
      <Icon.Linear />
      Two points
    </Select.Item>
    <Select.Item<curve.Type> itemKey="linear" textValue="Linear">
      <Icon.Angle />
      Linear
    </Select.Item>
    <Select.Item<curve.Type> itemKey="table" textValue="Table">
      <Icon.Table />
      Table
    </Select.Item>
    <Select.Item<curve.Type> itemKey="polynomial" textValue="Polynomial">
      <Icon.Function />
      Polynomial
    </Select.Item>
  </>
);

interface UseKindReturn {
  kind: curve.Type;
  preview?: boolean;
  onChange: (kind: curve.Type) => void;
}

const useKind = (): UseKindReturn => {
  const { value, onChange, preview } = Form.useField(formPath.curve);
  // Each kind comes from the last curve that the user edited, not from the one before
  // it, so a look at another kind loses no point of a table.
  const [{ edited, shown }, setLast] = useState({ edited: value, shown: value });
  const handleChange = (kind: curve.Type): void => {
    const from = deep.equal(value, shown) ? edited : value;
    const next = convert(from, kind);
    setLast({ edited: from, shown: next });
    onChange(next);
  };
  return { kind: value.type, preview, onChange: handleChange };
};

const SelectKind = (): ReactElement => {
  const { kind, preview, onChange } = useKind();
  return (
    <Input.Item label="Scale by" padHelpText={false}>
      <Select.Buttons<curve.Type> value={kind} onChange={onChange} preview={preview}>
        {KINDS}
      </Select.Buttons>
    </Input.Item>
  );
};

export interface FieldsProps extends Pick<CurveProps, "tableActions"> {}

export interface InlineFieldsProps extends FieldsProps {
  /** Focuses the unit first, for a scale that the user just created. */
  autoFocus?: boolean;
}

/** The kind of curve and the unit it gives, on one line: "Two points to psi". */
const KindAndUnit = ({
  autoFocus,
}: Pick<InlineFieldsProps, "autoFocus">): ReactElement => {
  const { kind, preview, onChange } = useKind();
  return (
    <Input.Item label="Scale by" padHelpText={false}>
      <Flex.Box x align="center" gap="small" wrap className={CSS.BE(CLASS, "kind")}>
        <Select.Simple<curve.Type>
          resourceName="scale by"
          searchHidden
          value={kind}
          onChange={onChange}
          preview={preview}
          allowNone={false}
          grow
        >
          {KINDS}
        </Select.Simple>
        <Text.Text color={9} className={CSS.BE(CLASS, "joiner")}>
          to
        </Text.Text>
        <Form.TextField
          path={formPath.outputUnit}
          showLabel={false}
          showHelpText={false}
          grow={false}
          inputProps={{
            "aria-label": "Unit of the value",
            placeholder: "None",
            autoFocus,
            className: CSS.BE(CLASS, "unit"),
          }}
        />
      </Flex.Box>
    </Input.Item>
  );
};

const NO_DATE = "0";

interface DateFieldProps {
  path: typeof formPath.calibrated;
  label: string;
}

const DateField = ({ path, label }: DateFieldProps): ReactElement => {
  const { set, remove, mode } = Form.useContext();
  const value = Form.useFieldValue(path, { optional: true });
  return (
    <Input.Item label={label} padHelpText={false}>
      <Input.DateTime
        value={value == null ? NO_DATE : value.valueOf().toString()}
        onChange={(next) =>
          next === NO_DATE ? remove(path) : set(path, new TimeStamp(next))
        }
        emptyValue={NO_DATE}
        clearLabel="No date"
        placeholder="None"
        resolution={TimeSpan.DAY}
        preview={mode === "preview"}
        aria-label={label}
        className={CSS.BE(CLASS, "date")}
      />
    </Input.Item>
  );
};

/**
 * The fields of a scale, over the form around them: its units, its curve, and the facts
 * from the calibration sheet of the sensor.
 */
export const Fields = ({ tableActions }: FieldsProps): ReactElement => {
  const { type } = Form.useFieldValue(formPath.curve);
  const Params = CURVES[type];
  return (
    <Flex.Box y className={CSS.B(CLASS)} gap="large">
      <Input.Item label="Units" padHelpText={false}>
        <Flex.Box x align="center" gap="small">
          <Form.TextField
            path={formPath.inputUnit}
            showLabel={false}
            showHelpText={false}
            grow={false}
            inputProps={{
              "aria-label": "Unit of the reading",
              placeholder: "None",
              className: CSS.BE(CLASS, "number"),
            }}
          />
          <Text.Text color={9} className={CSS.BE(CLASS, "joiner")}>
            to
          </Text.Text>
          <Form.TextField
            path={formPath.outputUnit}
            showLabel={false}
            showHelpText={false}
            grow={false}
            inputProps={{
              "aria-label": "Unit of the value",
              placeholder: "None",
              className: CSS.BE(CLASS, "number"),
            }}
          />
        </Flex.Box>
      </Input.Item>
      <SelectKind />
      <Params tableActions={tableActions} />
      <Flex.Box x gap="large" wrap>
        <Form.TextField
          path={formPath.serialNumber}
          label="Serial number"
          padHelpText={false}
          inputProps={{ placeholder: "None", className: CSS.BE(CLASS, "serial") }}
        />
        <DateField path={formPath.calibrated} label="Calibrated" />
        <DateField path={formPath.due} label="Due" />
      </Flex.Box>
    </Flex.Box>
  );
};

/**
 * The fields that turn a reading into a value, one on each line of the stacked sections
 * around them: the unit of the value and the curve. The input gives the other unit.
 */
export const InlineFields = ({
  autoFocus = false,
  tableActions,
}: InlineFieldsProps): ReactElement => {
  const { type } = Form.useFieldValue(formPath.curve);
  const Params = CURVES[type];
  return (
    <>
      <KindAndUnit autoFocus={autoFocus} />
      <Params stacked tableActions={tableActions} />
    </>
  );
};
