// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { deep, record } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useId } from "react";

import { context } from "@/context";
import { useFieldValue, useStatuses } from "@/form/useField";
import { Input } from "@/input";
import type { Status } from "@/status";

interface RowsContextValue {
  /** @returns the id of the text for the field at the path, if the rows show it. */
  messageID: (path: string) => string | undefined;
}

const [Context, useRows] = context.create<RowsContextValue | null>({
  defaultValue: null,
  displayName: "Form.RowsContext",
});

interface RowStatuses {
  /** The statuses that the line names and counts. */
  shown: Input.FieldStatus[];
  /** The statuses of the detailed row. */
  detailed: Input.FieldStatus[];
}

const [StatusesContext, useRowStatuses] = context.create<RowStatuses | null>({
  defaultValue: null,
  displayName: "Form.RowStatusesContext",
});

/**
 * @returns the id of the text in the enclosing {@link Rows} that shows the message of
 * the field at the path, or undefined when no text there shows it.
 */
export const useRowMessageID = (path: deep.Target<unknown>): string | undefined =>
  useRows()?.messageID(String(path));

export interface RowsProps<E extends record.Keyed<string>> extends PropsWithChildren {
  /** The path of the list whose entries the rows show. */
  path: deep.Target<E[]>;
  /** Names a row in the {@link RowErrorLine}, such as "port0/line2". */
  rowName: (entry: E, index: number) => string;
  /**
   * The fields that the rows show with no help text, by their path in the entry. Each
   * has the word that follows the name of the row, or "" for the name alone.
   */
  fields: Record<string, string>;
  /**
   * Statuses that the form does not hold, such as a failed read, each keyed by the path
   * of its field. A status in the form takes the place of one here.
   */
  statuses?: Status.Crude[];
  /**
   * The key of the row whose details show beside the rows, with the text of its errors.
   * The {@link RowErrorLine} leaves these errors out.
   */
  detailed?: string;
}

/**
 * Wraps a list whose rows have no room for help text. A {@link RowErrorLine} in it
 * shows the errors of the rows' fields in place of their tooltips.
 */
export const Rows = <E extends record.Keyed<string>>({
  path,
  rowName,
  fields,
  statuses: given = [],
  detailed,
  children,
}: RowsProps<E>): ReactElement => {
  const id = useId();
  const list = String(path);
  const entries = useFieldValue(path);
  const all = [...useStatuses(path), ...given];
  const statusesOf = (entry: E, i: number): Input.FieldStatus[] =>
    Object.entries(fields).flatMap(([field, word]) => {
      const at = `${entry.key}.${field}`;
      const status = all.find(({ key }) => key === `${list}.${at}`);
      if (status == null) return [];
      const { variant, message } = status;
      const row = rowName(entry, i);
      const name = word === "" ? row : `${row} ${word}`;
      return [{ id: `${id}-${at}`, name, variant, message }];
    });
  const statuses: RowStatuses = { shown: [], detailed: [] };
  entries.forEach((entry, i) =>
    statuses[entry.key === detailed ? "detailed" : "shown"].push(
      ...statusesOf(entry, i),
    ),
  );
  const value: RowsContextValue = {
    messageID: (path) => {
      if (!path.startsWith(`${list}.`)) return undefined;
      const at = path.slice(list.length + 1);
      const field = at.slice(at.indexOf(".") + 1);
      return field in fields ? `${id}-${at}` : undefined;
    },
  };
  return (
    <Context value={value}>
      <StatusesContext value={statuses}>{children}</StatusesContext>
    </Context>
  );
};

export interface RowErrorLineProps extends Pick<Input.ErrorLineProps, "className"> {}

/**
 * The {@link Input.ErrorLine} of the enclosing {@link Rows}. It reads the form, so it
 * also names a field of a row that is out of view. Place it outside the scroll area.
 *
 * @throws {Error} if there is no enclosing {@link Rows}.
 */
export const RowErrorLine = (props: RowErrorLineProps): ReactElement => {
  const statuses = useRowStatuses();
  if (statuses == null)
    throw new Error("Form.RowErrorLine must be used within Form.Rows");
  return (
    <>
      <Input.ErrorLine {...props} statuses={statuses.shown} />
      {statuses.detailed.map(({ id, message }) => (
        <span key={id} id={id} hidden>
          {message}
        </span>
      ))}
    </>
  );
};
