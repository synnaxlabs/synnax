// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Project } from "@/project";

const OWN = uuid.create();
const OTHER = uuid.create();

const inDocument = (project?: string) => {
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Project.DocumentProvider value={project}>{children}</Project.DocumentProvider>
  );
  return { wrapper: Wrapper };
};

describe("useDocumentFilter", () => {
  it.each([
    {
      name: "a document of a project",
      options: inDocument(OWN),
      accepts: [true, false],
    },
    {
      name: "a document in no project",
      options: inDocument(),
      accepts: [false, false],
    },
    { name: "no document", options: undefined, accepts: [true, true] },
  ])("should accept what $name can refer to", ({ options, accepts }) => {
    const { result } = renderHook(() => Project.useDocumentFilter(), options);
    expect([{ project: OWN }, { project: OTHER }].map(result.current)).toEqual(accepts);
    expect(result.current({})).toBe(true);
  });
});
