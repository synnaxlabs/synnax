// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, Synnax } from "@synnaxlabs/client";
import { id } from "@synnaxlabs/x";
import { render, type RenderResult } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { type Mock, vi } from "vitest";

import { Enumeration } from "@/enumeration";
import { createSynnaxWrapper } from "@/testutil";

export const createEntry = (
  name: string,
  value: number,
  extra: Partial<enumeration.Entry> = {},
): enumeration.Entry => ({ key: id.create(), name, value, abnormal: false, ...extra });

export const createEnumeration = async (
  client: Synnax,
  entries: enumeration.Entry[],
): Promise<enumeration.Enumeration> =>
  await client.enumerations.create({ name: id.create(), entries });

export type OnChange = (edit: Enumeration.Edit) => void;

/** @returns the entries that each edit changes, for each edit that changes any. */
export const changes = (onChange: Mock<OnChange>): enumeration.Entry[][] =>
  onChange.mock.calls
    .map(([edit]) => edit.changed)
    .filter((changed) => changed.length > 0);

export interface RenderTableProps {
  initial: enumeration.Entry[];
  onChange?: OnChange;
  preview?: boolean;
}

/** Holds the entries of a table and applies each edit, as a form would. */
export const TableHarness = ({
  initial,
  onChange,
  ...rest
}: RenderTableProps): ReactElement => {
  const [value, setValue] = useState(initial);
  return (
    <Enumeration.Table
      value={value}
      onChange={(edit) => {
        onChange?.(edit);
        const { changed, added, removed } = edit;
        setValue((prev) => [
          ...prev
            .filter((e) => !removed.includes(e.key))
            .map((e) => changed.find((c) => c.key === e.key) ?? e),
          ...added,
        ]);
      }}
      onMove={vi.fn()}
      {...rest}
    />
  );
};

const NO_CLIENT_WRAPPER = createSynnaxWrapper({ client: null });

/** Renders a {@link TableHarness}. */
export const renderTable = (
  props: RenderTableProps,
  wrapper: FC<PropsWithChildren> = NO_CLIENT_WRAPPER,
): RenderResult => render(<TableHarness {...props} />, { wrapper });

/** Gives the forms below it a create prompt that never opens. */
export const CreatePromptStub = ({ children }: PropsWithChildren): ReactElement => (
  <Enumeration.CreatePromptProvider value={vi.fn()}>
    {children}
  </Enumeration.CreatePromptProvider>
);
