// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { state } from "@synnaxlabs/lyra/state";
import { binary, type deep, type record } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import * as z from "zod";

import { FS } from "@/platform/fs";

const tableSchema = z.record(z.string(), z.array(z.unknown()));

/** Keeps the appended row's pre-scaled value above the one before it. */
const createRow = (rows: Input.TableCell[][]): Input.TableCell[] => {
  const last = rows.at(-1);
  return [last == null ? 0 : Number(last[0]) + 1, 0];
};

/**
 * @returns The error to show when the two columns hold a different number of values, or
 * null when they pair up.
 */
const lengthMismatch = (preScaled: number[], scaled: number[]): string | null =>
  preScaled.length === scaled.length
    ? null
    : `Pre-scaled ${preScaled.length} values and scaled ${scaled.length} values must be the same length`;

// A column that ends before the file does ends in empty cells, which hold no points.
const column = (
  table: Record<string, unknown[]>,
  key: string,
): number[] | undefined => {
  const values = table[key];
  return values?.slice(0, values.findLastIndex((v) => v != null) + 1) as
    number[] | undefined;
};

/** @returns The error to show when the column has an empty cell, or null. */
const emptyCell = (column: string, values: unknown[]): string | null =>
  values.some((v) => v == null) ? `Column ${column} has an empty cell` : null;

export interface TableScaleFormProps {
  /** The form path of the table scale. */
  path: deep.Path<{ preScaledVals: number[]; scaledVals: number[] }>;
}

/**
 * Edits the pre-scaled and scaled value pairs of a table scale. The pairs are typed in
 * directly or loaded from two columns of a CSV.
 */
export const TableScaleForm = ({ path }: TableScaleFormProps): ReactElement => {
  const stateKey = String(path);
  const [rawCol, setRawCol] = state.usePersisted<string>("Raw", `${stateKey}.rawCol`);
  const [scaledCol, setScaledCol] = state.usePersisted<string>(
    "Scaled",
    `${stateKey}.scaledCol`,
  );
  const [colOptions, setColOptions] = state.usePersisted<record.KeyedNamed<string>[]>(
    [],
    `${stateKey}.colOptions`,
  );
  const [filename, setFilename] = state.usePersisted<string>("", `${stateKey}.path`);
  // The parsed table persists beside the form state, so a column change after a
  // remount recomputes the values without re-reading the file.
  const [table, setTable] = state.usePersisted<Record<string, unknown[]>>(
    {},
    `${stateKey}.table`,
  );
  const preScaled = Form.useField(path.preScaledVals);
  const scaled = Form.useField(path.scaledVals);

  const length = Math.max(preScaled.value.length, scaled.value.length);
  const rows = Array.from({ length }, (_, i) => [
    preScaled.value[i] ?? 0,
    scaled.value[i] ?? 0,
  ]);

  const applyColumns = (
    value: Record<string, unknown[]>,
    raw: string,
    scaledKey: string,
  ) => {
    const preScaledValues = column(value, raw);
    const scaledValues = column(value, scaledKey);
    const message =
      (preScaledValues != null ? emptyCell(raw, preScaledValues) : null) ??
      (scaledValues != null ? emptyCell(scaledKey, scaledValues) : null) ??
      (preScaledValues != null && scaledValues != null
        ? lengthMismatch(preScaledValues, scaledValues)
        : null);
    if (message != null) {
      // Loading the values would fill the empty or missing ones with zeros, giving the
      // scale points the CSV never held.
      preScaled.setStatus({ variant: "error", message });
      return;
    }
    if (preScaledValues != null) preScaled.onChange(preScaledValues);
    if (scaledValues != null) scaled.onChange(scaledValues);
  };

  const handleFileChange = (value: z.infer<typeof tableSchema>, name: string) => {
    setFilename(name);
    setTable(value);
    const keys = Object.keys(value).filter(
      (key) =>
        Array.isArray(value[key]) && value[key].every((v) => isFinite(Number(v))),
    );
    setColOptions(keys.map((key) => ({ key, name: key })));
    const raw = keys.length > 0 ? keys[0] : rawCol;
    const scaledKey = keys.length > 1 ? keys[1] : scaledCol;
    if (keys.length > 0) setRawCol(raw);
    if (keys.length > 1) setScaledCol(scaledKey);
    applyColumns(value, raw, scaledKey);
  };

  const handleRawColChange = (value: string) => {
    setRawCol(value);
    applyColumns(table, value, scaledCol);
  };

  const handleScaledColChange = (value: string) => {
    setScaledCol(value);
    applyColumns(table, rawCol, value);
  };

  const handleRowsChange = (next: Input.TableCell[][]) => {
    preScaled.onChange(next.map(([raw]) => Number(raw)));
    scaled.onChange(next.map(([, value]) => Number(value)));
  };

  const colItems = colOptions.map(({ key, name }) => (
    <Select.Item key={key} itemKey={key}>
      {name}
    </Select.Item>
  ));
  const { preview } = preScaled;
  const status =
    preScaled.status.variant !== "success" ? preScaled.status : scaled.status;
  // A scale stored with unpaired columns renders zeros for the values it never held, so
  // name the problem before an edit commits them.
  const mismatch = lengthMismatch(preScaled.value, scaled.value);
  return (
    <>
      {preview !== true && (
        <>
          <Input.Item label="Table CSV" padHelpText>
            <FS.InputFile<typeof tableSchema>
              value={filename}
              onChange={handleFileChange}
              title="Select a table CSV"
              extension="csv"
              schema={tableSchema}
              decoder={binary.CSV_CODEC}
            />
          </Input.Item>
          {colOptions.length > 0 && (
            <>
              <Input.Item label="Raw column" padHelpText>
                <Select.Simple<string>
                  resourceName="raw column"
                  value={rawCol}
                  onChange={handleRawColChange}
                >
                  {colItems}
                </Select.Simple>
              </Input.Item>
              <Input.Item label="Scaled column" padHelpText>
                <Select.Simple<string>
                  resourceName="scaled column"
                  searchName="column"
                  value={scaledCol}
                  onChange={handleScaledColChange}
                >
                  {colItems}
                </Select.Simple>
              </Input.Item>
            </>
          )}
        </>
      )}
      <Input.Item
        label="Values"
        padHelpText
        helpText={mismatch ?? status.message}
        status={mismatch != null ? "error" : status.variant}
      >
        <Input.Table
          value={rows}
          onChange={handleRowsChange}
          createRow={createRow}
          preview={preview}
          rowLabel={(index) => (index + 1).toString()}
          resourceName="point"
        >
          <Input.TableColumn name="Pre-scaled" />
          <Input.TableColumn name="Scaled" />
        </Input.Table>
      </Input.Item>
    </>
  );
};
