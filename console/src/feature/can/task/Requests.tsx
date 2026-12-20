// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/can/task/Requests.css";

import { can } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { binary, deep, type xy } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import type { z } from "zod";

import { Bus } from "@/feature/can/bus";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const CONFIG = deep.path<{ config: can.ReadConfig }>().config;

const MAX_STANDARD_ID = 0x7ff;

/** The columns of the table, in order. The last two need CAN FD. */
const FIELDS = [
  "id",
  "extended",
  "data",
  "rate",
  "fd",
  "bitrateSwitched",
] as const satisfies (keyof can.FrameRequest)[];

const RATE = FIELDS.indexOf("rate");

// Many devices ignore a frame of fewer than 8 bytes.
const NEW_REQUEST = can.frameRequestZ.omit({ key: true }).parse({
  type: "frame",
  id: 0,
  data: new Uint8Array(8),
});

// The task cache holds config as the Core sent it, so the data can be base64.
const bytesOf = ({ data }: can.Request): Uint8Array => binary.bytesZ.parse(data);

const parseData = (text: string): ICD.Parsed<string> => {
  const bytes = ICD.parseHexBytes(text);
  if (bytes == null)
    return { error: "Data must be pairs of hex digits, such as 02 01" };
  return { value: ICD.formatHexBytes(bytes) };
};

/** @returns the rate that pasted text spells, or null when the Core refuses it. */
const parseRate = (text: string): number | null =>
  can.frameRequestZ.shape.rate.safeParse(Number(text)).data ?? null;

/** @returns the value that text spells, or null, as a pasted cell reads it. */
const orNull =
  <V,>(parse: (text: string) => ICD.Parsed<V>) =>
  (text: string): V | null => {
    const parsed = parse(text);
    return "error" in parsed ? null : parsed.value;
  };

// The data cell holds text, since the table compares the values of a cell.
const toCells = (request: can.Request): Input.TableCell[] =>
  FIELDS.map((f) => (f === "data" ? ICD.formatHexBytes(bytesOf(request)) : request[f]));

const fromCells = (
  [id, extended, data, rate, fd, bitrateSwitched]: Input.TableCell[],
  prev: can.Request,
): can.Request => {
  const next = {
    ...prev,
    id: Number(id),
    extended: extended === true,
    data: binary.bytesZ.parse(ICD.parseHexBytes(String(data))),
    rate: Number(rate),
    fd: fd === true,
    bitrateSwitched: bitrateSwitched === true,
  };
  // Only an extended frame holds the ID, and only a CAN FD frame switches bitrates.
  if (next.id !== prev.id && next.id > MAX_STANDARD_ID) next.extended = true;
  if (next.bitrateSwitched && !prev.bitrateSwitched) next.fd = true;
  if (!next.fd) next.bitrateSwitched = false;
  return next;
};

/**
 * @returns a schema that reports the requests that the bus cannot send, as after an
 * edit to the bus. The Core refuses each other problem when the request is saved.
 */
const createRequestsZ = ({ name, fd, listenOnly }: can.bus.Bus): z.ZodType =>
  Task.check<can.Request[]>((requests, report) => {
    if (listenOnly && requests.length > 0)
      report([], `CAN bus ${name} is listen-only, so it cannot send requests`);
    if (fd != null) return;
    requests.forEach((r, i) => {
      if (r.fd) report([i, "fd"], `CAN bus ${name} has no CAN FD`);
    });
  });

interface FormattedCellProps<V> extends Input.TableCellProps<V> {
  format: (value: V) => string;
  parse: (text: string) => ICD.Parsed<V>;
}

/**
 * A cell for a value written in a format. Text that does not parse stays in the cell
 * with its error until the next edit, and the value stays as it was.
 */
const FormattedCell = <V,>({
  value,
  onChange,
  format,
  parse,
  ...rest
}: FormattedCellProps<V>): ReactElement => {
  const [refused, setRefused] = useState<{ text: string; error: string } | null>(null);
  return (
    <Input.Text
      {...rest}
      onlyChangeOnBlur
      value={refused?.text ?? format(value)}
      status={refused == null ? undefined : "error"}
      aria-invalid={refused == null ? undefined : true}
      tooltip={refused?.error}
      onChange={(text) => {
        const parsed = parse(text);
        if ("error" in parsed) return setRefused({ text, error: parsed.error });
        setRefused(null);
        onChange(parsed.value);
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") setRefused(null);
      }}
    />
  );
};

interface TableProps {
  path: deep.Target<can.Request[]>;
  bus: can.bus.Bus;
}

const Table = ({ path, bus }: TableProps): ReactElement | null => {
  const { set, batch, mode } = Form.useContext();
  const { push, remove } = Form.useFieldListUtils(path);
  const requests = Form.useFieldValue(path);
  Form.useCheck(path, createRequestsZ(bus));
  const statuses = Form.useStatuses(path);
  const statusAt = (...parts: string[]) =>
    statuses.find(({ key }) => key === [path, ...parts].join(deep.SEPARATOR));
  const preview = mode === "preview";
  if (preview && requests.length === 0) return null;

  const entries = deep.widen<unknown>(path);
  const rows = requests.map(toCells);
  const handleChange = (next: Input.TableCell[][]) => {
    batch(() => {
      requests.forEach((prev, i) => {
        if (next[i].every((cell, j) => cell === rows[i][j])) return;
        const request = fromCells(next[i], prev);
        const cells = toCells(request);
        // One write for each field keeps another user's edit to a different field.
        FIELDS.forEach((f, j) => {
          if (j !== RATE && cells[j] !== rows[i][j])
            set(entries[prev.key][f], request[f]);
        });
      });
      const added = next.slice(requests.length);
      push(
        added.map((cells) => fromCells(cells, can.frameRequestZ.parse(NEW_REQUEST))),
      );
    });
    // A batch sends each write, so a rate that the Core refuses would revert. The form
    // holds a rate written alone, with its error.
    requests.forEach(({ key }, i) => {
      if (next[i][RATE] !== rows[i][RATE]) set(entries[key].rate, next[i][RATE]);
    });
  };

  const error = statusAt();
  const columns = [
    <Input.TableColumn key="id" name="ID" width={18} parse={orNull(ICD.parseCANID)}>
      {(p) => <FormattedCell {...p} format={ICD.formatHex} parse={ICD.parseCANID} />}
    </Input.TableColumn>,
    <Input.TableColumn key="extended" name="Extended ID" type="boolean" width={16} />,
    <Input.TableColumn
      key="data"
      name="Data"
      type="string"
      width={31}
      parse={orNull(parseData)}
    >
      {(p) => <FormattedCell {...p} format={(text) => text} parse={parseData} />}
    </Input.TableColumn>,
    <Input.TableColumn key="rate" name="Rate" width={16} parse={parseRate}>
      {(p) => <Input.Numeric {...p} endContent="Hz" showDragHandle={false} />}
    </Input.TableColumn>,
  ];
  if (bus.fd != null || requests.some(({ fd }) => fd))
    columns.push(
      <Input.TableColumn key="fd" name="CAN FD" type="boolean" width={10} />,
      <Input.TableColumn
        key="bitrateSwitched"
        name="Bitrate switch"
        type="boolean"
        width={18}
      />,
    );
  return (
    <Input.Item
      label="Requests"
      padHelpText={false}
      helpText={error?.message}
      status={error?.variant}
    >
      <div className={CSS.B("can-requests")}>
        <Input.Table
          value={rows}
          onChange={handleChange}
          onRemove={(i) => remove(requests[i].key)}
          createRow={() => toCells({ ...NEW_REQUEST, key: "" })}
          rowKey={(i) => requests[i].key}
          resourceName="request"
          cellStatus={({ x, y }: xy.XY) =>
            requests[y] == null ? undefined : statusAt(requests[y].key, FIELDS[x])
          }
          preview={preview}
        >
          {columns}
        </Input.Table>
      </div>
    </Input.Item>
  );
};

interface BusTableProps extends Omit<TableProps, "bus"> {
  device: can.bus.Key;
}

const BusTable = ({ device, path }: BusTableProps): ReactElement => (
  <Table path={path} bus={Bus.use({ key: device })} />
);

/**
 * The requests that a CAN read task sends the device of an entry, one at a time. The
 * columns of CAN FD show on a bus with CAN FD, and while a request uses it.
 */
export const Requests = ({ entry }: ICD.EntryRequestsProps): ReactElement | null => {
  const device = Form.useFieldValue(CONFIG.device, { optional: true });
  if (device == null) return null;
  return <BusTable device={device} path={CONFIG.entries[entry].requests} />;
};
