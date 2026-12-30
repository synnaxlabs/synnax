// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/ni/device";
import type { DigitalChannel } from "@/feature/ni/task/types";
import type { Task } from "@/platform/task";

/** The device, port, and line columns of a digital task's record table. */
export const LINE_COLUMNS: List.Column[] = [
  { name: "Device", width: "36rem", field: true },
  { name: "Port", width: "18rem", field: true },
  { name: "Line", width: "18rem", field: true },
];

/** Names the fields of {@link LineCells}, as the ports of the device are named. */
export const LINE_ERRORS: Task.RowErrors<DigitalChannel> = {
  rowName: ({ port, line }) => `port${port}/line${line}`,
  fields: { device: "device", port: "", line: "" },
};

interface NumberCellProps {
  path: deep.Target<number>;
  label: string;
}

const NumberCell = ({ path, label }: NumberCellProps): ReactElement => (
  <List.Cell>
    <Form.NumericField
      path={path}
      showLabel={false}
      showHelpText={false}
      inputProps={{ variant: "shadow", showDragHandle: false, "aria-label": label }}
    />
  </List.Cell>
);

export interface LineCellsProps<C extends DigitalChannel> {
  path: deep.Target<C>;
}

/** The device, port, and line cells of a digital channel. */
export const LineCells = <C extends DigitalChannel>({
  path,
}: LineCellsProps<C>): ReactElement => {
  const { device, port, line } = deep.widen<DigitalChannel>(path);
  return (
    <>
      <List.Cell>
        <Device.Select
          path={device}
          showLabel={false}
          showHelpText={false}
          variant="shadow"
        />
      </List.Cell>
      <NumberCell path={port} label="Port" />
      <NumberCell path={line} label="Line" />
    </>
  );
};
