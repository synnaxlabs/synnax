// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { ICD, Project } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

export interface DocumentProps extends PropsWithChildren {
  icdKey: icd.Key;
}

/**
 * Gives the pickers below it the project of the ICD, for an editor of the ICD that sits
 * in the form of a task. The task can be in a project when the ICD is global.
 */
export const Document = ({ icdKey, children }: DocumentProps): ReactElement => {
  const { data } = ICD.useResult({ key: icdKey });
  return (
    <Project.DocumentProvider value={data == null ? null : data.project}>
      {children}
    </Project.DocumentProvider>
  );
};
