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
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Telem } from "@synnaxlabs/lyra/telem";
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
  raw: number;
  scaled: number;
}

const pointsOf = ({ raw, scaled }: curve.MapCurve): Point[] => [
  { raw: raw.lower, scaled: scaled.lower },
  { raw: raw.upper, scaled: scaled.upper },
];

const same = (a: Point[], b: Point[]): boolean =>
  a.every((p, i) => p.raw === b[i].raw && p.scaled === b[i].scaled);

const sorted = (points: Point[]): Point[] => points.toSorted((a, b) => a.raw - b.raw);

const TwoPoints = ({ stacked = false }: CurveProps): ReactElement => {
  const { set } = Form.useContext();
  const path = deep.variant(formPath.curve, "type", "map");
  const { value, status, preview } = Form.useField(path);
  const rawUnit = Form.useFieldValue(formPath.rawUnit);
  const scaledUnit = Form.useFieldValue(formPath.scaledUnit);
  const stored = pointsOf(value);
  // The scale stores its points in order of raw reading. The lines keep the order that
  // the user typed them in, so a line never moves under the cursor.
  const [typed, setTyped] = useState(stored);
  const points = same(sorted(typed), stored) ? typed : stored;
  const change = (index: number, next: Partial<Point>): void => {
    const changed = points.map((p, i) => (i === index ? { ...p, ...next } : p));
    setTyped(changed);
    const [a, b] = sorted(changed);
    set(path, {
      type: "map",
      raw: { lower: a.raw, upper: b.raw },
      scaled: { lower: a.scaled, upper: b.scaled },
    });
  };
  const failed = points[0].raw === points[1].raw;
  return (
    <Input.Item
      label="Points"
      padHelpText={false}
      status={failed || status.variant === "error" ? "error" : undefined}
      helpText={failed ? "The two points must have different raw readings" : undefined}
    >
      <Flex.Box
        y
        gap="small"
        className={CSS.cls(stacked && CSS.BEM(CLASS, "pairs", "stacked"))}
      >
        {points.map((point, i) => (
          <Flex.Box key={i} x align="center" gap="small" wrap={stacked}>
            <Input.Numeric
              aria-label={`Raw at point ${i + 1}`}
              value={point.raw}
              onChange={(next) => change(i, { raw: next })}
              endContent={rawUnit}
              showDragHandle={false}
              preview={preview}
              className={CSS.BE(CLASS, "number")}
            />
            <Text.Text color={9} className={CSS.BE(CLASS, "joiner")}>
              =
            </Text.Text>
            <Input.Numeric
              aria-label={`Scaled at point ${i + 1}`}
              value={point.scaled}
              onChange={(next) => change(i, { scaled: next })}
              endContent={scaledUnit}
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
  const rawUnit = Form.useFieldValue(formPath.rawUnit);
  const scaledUnit = Form.useFieldValue(formPath.scaledUnit);
  const perUnit =
    rawUnit === "" || scaledUnit === "" ? undefined : `${scaledUnit} per ${rawUnit}`;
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
          endContent: scaledUnit,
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
  const rawUnit = Form.useFieldValue(formPath.rawUnit);
  const scaledUnit = Form.useFieldValue(formPath.scaledUnit);
  const outOfOrder = value.findIndex(({ raw }, i) => i > 0 && raw <= value[i - 1].raw);
  let reason: string | undefined;
  if (value.length < 2) reason = "A table needs at least two points";
  else if (outOfOrder !== -1)
    reason = "Each raw reading must be higher than the one before it";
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
            value={value.map(({ raw, scaled }) => [raw, scaled])}
            onChange={(rows) =>
              onChange(rows.map(([r, v]) => ({ raw: Number(r), scaled: Number(v) })))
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
            <Input.TableColumn name={heading("Raw", rawUnit)} />
            <Input.TableColumn name={heading("Scaled", scaledUnit)} />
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
  /** Focuses the first unit, for a scale that the user just created. */
  autoFocus?: boolean;
  /** Nobody knows the unit of the input, so the fields ask for the raw unit too. */
  rawUnitUnknown?: boolean;
}

interface UnitFieldProps extends Pick<Input.TextProps, "autoFocus" | "className"> {
  path: typeof formPath.rawUnit;
  label: string;
}

const UnitField = ({ path, label, ...rest }: UnitFieldProps): ReactElement => (
  <Form.TextField
    path={path}
    showLabel={false}
    showHelpText={false}
    grow={false}
    inputProps={{ "aria-label": label, placeholder: "None", ...rest }}
  />
);

const To = (): ReactElement => (
  <Text.Text color={9} className={CSS.BE(CLASS, "joiner")}>
    to
  </Text.Text>
);

interface UnitPairProps
  extends Pick<CurveProps, "stacked">, Pick<InlineFieldsProps, "autoFocus"> {}

/** The raw unit and the scaled unit, on one line: "V to psi". */
const UnitPair = ({ stacked = false, autoFocus }: UnitPairProps): ReactElement => (
  <Input.Item label="Units" padHelpText={false}>
    <Flex.Box
      x
      align="center"
      gap="small"
      wrap={stacked}
      className={CSS.cls(stacked && CSS.BEM(CLASS, "pairs", "stacked"))}
    >
      <UnitField
        path={formPath.rawUnit}
        label="Raw unit"
        autoFocus={autoFocus}
        className={CSS.BE(CLASS, "number")}
      />
      <To />
      <UnitField
        path={formPath.scaledUnit}
        label="Scaled unit"
        className={CSS.BE(CLASS, "number")}
      />
    </Flex.Box>
  </Input.Item>
);

const KindDropdown = (): ReactElement => {
  const { kind, preview, onChange } = useKind();
  return (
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
  );
};

/** The kind of curve and the unit it gives, on one line: "Two points to psi". */
const KindAndUnit = ({
  autoFocus,
}: Pick<InlineFieldsProps, "autoFocus">): ReactElement => (
  <Input.Item label="Scale by" padHelpText={false}>
    <Flex.Box x align="center" gap="small" wrap className={CSS.BE(CLASS, "kind")}>
      <KindDropdown />
      <To />
      <UnitField
        path={formPath.scaledUnit}
        label="Scaled unit"
        autoFocus={autoFocus}
        className={CSS.BE(CLASS, "unit")}
      />
    </Flex.Box>
  </Input.Item>
);

const NO_DATE = "0";

interface DateFieldProps {
  path: typeof formPath.calibrated;
  label: string;
  warning?: string;
}

const DateField = ({ path, label, warning }: DateFieldProps): ReactElement => {
  const { set, remove, mode } = Form.useContext();
  const value = Form.useFieldValue(path, { optional: true });
  const status = warning == null ? undefined : "warning";
  return (
    <Input.Item label={label} padHelpText={false} helpText={warning} status={status}>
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
        status={status}
        className={CSS.BE(CLASS, "date")}
      />
    </Input.Item>
  );
};

/**
 * The dates of the last and the next calibration. A date that cannot be right warns and
 * still saves, because each edit saves alone: a new calibration date is often after the
 * old due date until the user changes that one too.
 */
const Dates = (): ReactElement => {
  const calibrated = Form.useFieldValue(formPath.calibrated, { optional: true });
  const due = Form.useFieldValue(formPath.due, { optional: true });
  const now = useNow((now) => Telem.Text.nextMidnight(now));
  const future = calibrated?.after(Telem.Text.toUTCDay(now)) === true;
  const early = calibrated != null && due?.before(calibrated) === true;
  return (
    <>
      <DateField
        path={formPath.calibrated}
        label="Calibrated"
        warning={future ? "Date is in the future" : undefined}
      />
      <DateField
        path={formPath.due}
        label="Due"
        warning={early ? "Date is before the calibration" : undefined}
      />
    </>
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
      <UnitPair />
      <SelectKind />
      <Params tableActions={tableActions} />
      <Flex.Box x gap="large" wrap>
        <Form.TextField
          path={formPath.serialNumber}
          label="Serial number"
          padHelpText={false}
          inputProps={{ placeholder: "None", className: CSS.BE(CLASS, "serial") }}
        />
        <Dates />
      </Flex.Box>
    </Flex.Box>
  );
};

/**
 * The fields that turn a raw reading into a scaled value, one on each line of the
 * stacked sections around them: the units and the curve. The raw unit shows only when
 * the input does not give it.
 */
export const InlineFields = ({
  autoFocus = false,
  rawUnitUnknown = false,
  tableActions,
}: InlineFieldsProps): ReactElement => {
  const { type } = Form.useFieldValue(formPath.curve);
  const Params = CURVES[type];
  return (
    <>
      {rawUnitUnknown ? (
        <>
          <Input.Item label="Scale by" padHelpText={false}>
            <KindDropdown />
          </Input.Item>
          <UnitPair stacked autoFocus={autoFocus} />
        </>
      ) : (
        <KindAndUnit autoFocus={autoFocus} />
      )}
      <Params stacked tableActions={tableActions} />
    </>
  );
};
