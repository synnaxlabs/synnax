// Copyright 2026 Synnax Labs, Inc.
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

/** A record that a project can hold, or that is global. */
interface Member {
  project?: project.Key;
}

/**
 * Returns a filter that accepts the records that the document around the caller can
 * refer to: the global ones and those of its project. With no document around, it
 * accepts every record.
 */
export const useDocumentFilter = (): ((record: Member) => boolean) => {
  const document = useContext();
  return (record) =>
    document === null || record.project == null || record.project === document;
};
