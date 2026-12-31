// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Scale } from "@synnaxlabs/pluto";
import { csv, type curve, deep, type record } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Runtime } from "@/platform/runtime";

/** A column of a CSV file. */
interface Column extends record.KeyedNamed<string> {
  /** One cell for each line of the file, with an empty text where the line has none. */
  cells: string[];
}

const isNumber = (cell: string): boolean => cell !== "" && isFinite(Number(cell));

/** @returns the columns of the file that hold only numbers and empty cells. */
const numberColumns = (text: string): Column[] => {
  const lines = csv.parseBlock(text);
  const [first = []] = lines;
  const hasHeading = !first.some(isNumber);
  const body = hasHeading ? lines.slice(1) : lines;
  const width = Math.max(0, ...body.map((line) => line.length));
  return Array.from({ length: width }, (_, i) => {
    const heading = hasHeading ? (first[i] ?? "") : "";
    return {
      key: i.toString(),
      name: heading === "" ? `Column ${i + 1}` : csv.removeFormulaGuard(heading),
      cells: body.map((line) => line[i] ?? ""),
    };
  }).filter(
    ({ cells }) =>
      cells.some(isNumber) && cells.every((cell) => cell === "" || isNumber(cell)),
  );
};

/** @returns the points of the two columns, in order of raw reading. */
const pointsOf = (raw: Column, scaled: Column): curve.Breakpoint[] =>
  raw.cells
    .flatMap((cell, i) => {
      const other = scaled.cells[i];
      if (cell === "" && other === "") return [];
      if (cell === "" || other === "") {
        const [empty, filled] = cell === "" ? [raw, scaled] : [scaled, raw];
        throw new Error(
          `"${empty.name}" has an empty cell where "${filled.name}" has not`,
        );
      }
      return [{ raw: Number(cell), scaled: Number(other) }];
    })
    .toSorted((a, b) => a.raw - b.raw);

interface Loaded {
  columns: Column[];
  raw: string;
  scaled: string;
}

interface SelectColumnProps extends Input.Control<string> {
  label: string;
  columns: Column[];
}

const SelectColumn = ({ label, columns, ...rest }: SelectColumnProps): ReactElement => (
  <Input.Item label={label} padHelpText={false}>
    <Select.Simple<string>
      resourceName="column"
      allowNone={false}
      triggerProps={{ "aria-label": label, size: "small" }}
      {...rest}
    >
      {columns.map(({ key, name }) => (
        <Select.Item key={key} itemKey={key}>
          {name}
        </Select.Item>
      ))}
    </Select.Simple>
  </Input.Item>
);

/**
 * Fills the points of a table from a CSV file. A file with more than two columns of
 * numbers also shows which two it takes.
 */
export const LoadPoints = (): ReactElement => {
  const { set } = Form.useContext();
  const path = deep.variant(Scale.formPath.curve, "type", "table").breakpoints;
  const handleError = Status.useErrorHandler();
  const [loaded, setLoaded] = useState<Loaded>();
  const load = (next: Loaded): void => {
    const find = (key: string) => next.columns.find((column) => column.key === key);
    const raw = find(next.raw);
    const scaled = find(next.scaled);
    if (raw == null || scaled == null) return;
    set(path, pointsOf(raw, scaled));
    setLoaded(next);
  };
  const handlePick = (): void =>
    handleError(async () => {
      const file = await Runtime.pickFiles({
        title: "Load the points of a scale",
        extension: "csv",
      });
      if (file == null) return;
      const bytes = await Runtime.toBytes(await file.read());
      const columns = numberColumns(new TextDecoder().decode(bytes));
      if (columns.length < 2)
        throw new Error(`"${file.path}" needs two columns of numbers`);
      load({ columns, raw: columns[0].key, scaled: columns[1].key });
    }, "Failed to load points");
  const handleChange = (change: Partial<Loaded>): void => {
    if (loaded == null) return;
    handleError(() => load({ ...loaded, ...change }), "Failed to load points");
  };
  return (
    <Flex.Box x align="end" gap="medium" wrap>
      <Button.Button
        variant="text"
        size="small"
        textColor={9}
        onClick={handlePick}
        tooltip="Take the raw and scaled numbers from two columns of a file"
      >
        <Icon.Import />
        Load CSV
      </Button.Button>
      {loaded != null && loaded.columns.length > 2 && (
        <>
          <SelectColumn
            label="Raw"
            columns={loaded.columns}
            value={loaded.raw}
            onChange={(raw) => handleChange({ raw })}
          />
          <SelectColumn
            label="Scaled"
            columns={loaded.columns}
            value={loaded.scaled}
            onChange={(scaled) => handleChange({ scaled })}
          />
        </>
      )}
    </Flex.Box>
  );
};
