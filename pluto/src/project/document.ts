// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";

// Null means that no document is around, and undefined a document in no project.
const [Context, useContext] = context.create<project.Key | undefined | null>({
  defaultValue: null,
  displayName: "Project.DocumentContext",
});

/**
 * Gives the pickers below it the project of the document or shared record that they
 * edit, or undefined for one in no project. They then offer only the records that it
 * can refer to. See {@link useDocumentFilter}.
 */
export const DocumentProvider = Context;

/** @returns the project of the document around the caller, as its provider gives it. */
export const useDocument = (): project.Key | undefined | null => useContext();

/** A record that a project can hold, or that is global. */
export interface Member {
  project?: project.Key;
}

/**
 * Returns a filter that accepts the records that the document around the caller can
 * refer to: the global ones and those of its project. With no document around, it
 * accepts every record.
 * @param filter - A second filter that a record must also pass.
 */
export const useDocumentFilter = <R extends Member = Member>(
  filter?: (record: R) => boolean,
): ((record: R) => boolean) => {
  const document = useContext();
  return (record) =>
    (document === null || record.project == null || record.project === document) &&
    (filter == null || filter(record));
};

/** A where clause that can select channels by project, and the global ones. */
export interface DocumentWhere {
  or?: DocumentWhere[];
  projects?: project.Key[];
  global?: boolean;
}

/**
 * Adds to the where clause of a list of channels what the document around the caller
 * can refer to: the global channels and those of its project. With no document around,
 * it returns the clause as it is. A Core holds many channels, so the Core reads only
 * the usable ones. A shorter list takes {@link useDocumentFilter}.
 */
export const useDocumentWhere = <W extends { and?: W[] }>(
  where: W | undefined,
): W | (W & { and: (W | DocumentWhere)[] }) | undefined => {
  const document = useContext();
  if (document === null) return where;
  const usable: DocumentWhere =
    document === undefined
      ? { global: true }
      : { or: [{ projects: [document] }, { global: true }] };
  return { ...(where as W), and: [...(where?.and ?? []), usable] };
};
