// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { render, renderHook } from "@testing-library/react";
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

  it("should accept only the records that also pass the filter of the caller", () => {
    const { result } = renderHook(
      () =>
        Project.useDocumentFilter(
          ({ name }: { name: string; project?: string }) => name !== "b",
        ),
      inDocument(OWN),
    );
    expect(result.current({ name: "a", project: OWN })).toBe(true);
    expect(result.current({ name: "b", project: OWN })).toBe(false);
    expect(result.current({ name: "a", project: OTHER })).toBe(false);
  });
});

describe("useDocumentWhere", () => {
  interface Where {
    and?: Where[];
    name?: { eq: string };
    builtin?: boolean;
  }

  const named: Where = { name: { eq: "pt_01" } };

  it.each([
    {
      name: "the global records and those of the document's project",
      options: inDocument(OWN),
      usable: { or: [{ projects: [OWN] }, { global: true }] },
    },
    {
      name: "the global records for a document in no project",
      options: inDocument(),
      usable: { global: true },
    },
  ])("should add a clause for $name", ({ options, usable }) => {
    const { result, rerender } = renderHook(
      ({ where }: { where?: Where }) => Project.useDocumentWhere(where),
      { ...options, initialProps: {} },
    );
    expect(result.current).toEqual({ and: [usable] });
    rerender({ where: { ...named, and: [{ builtin: true }] } });
    expect(result.current).toEqual({ ...named, and: [{ builtin: true }, usable] });
  });

  it("should return the clause as it is with no document", () => {
    const { result } = renderHook(() => Project.useDocumentWhere(named));
    expect(result.current).toBe(named);
  });
});

describe("GlobalMark", () => {
  it.each([
    { name: "a global record in a project", document: OWN, record: {}, shown: true },
    {
      name: "a record of the project",
      document: OWN,
      record: { project: OWN },
      shown: false,
    },
    {
      name: "a global record in a global document",
      document: undefined,
      record: {},
      shown: false,
    },
  ])("should say Global only for a global record in a project: $name", (args) => {
    const { queryByText } = render(
      <Project.GlobalMark record={args.record} />,
      inDocument(args.document),
    );
    expect(queryByText("Global") != null).toBe(args.shown);
  });
});
