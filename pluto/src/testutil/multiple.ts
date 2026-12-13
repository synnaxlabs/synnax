// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { expect } from "vitest";

import { renderHookSuspended } from "@/testutil/render";

interface Named<K> {
  key: K;
  name: string;
}

type UseMultiple<K, R extends Named<K>> = (params: { keys: K[] }) => R[] | undefined;

const renderMultiple = async <K, R extends Named<K>>(
  useMultiple: UseMultiple<K, R>,
  keys: K[],
  wrapper: FC<PropsWithChildren>,
) => {
  const useRecords = () => useMultiple({ keys });
  return (await renderHookSuspended(useRecords, { wrapper })).result;
};

/** Renders a hook that retrieves records by key, and waits until it holds each key. */
export const expectMultiple = async <K, R extends Named<K>>(
  useMultiple: UseMultiple<K, R>,
  keys: K[],
  wrapper: FC<PropsWithChildren>,
): Promise<void> => {
  const result = await renderMultiple(useMultiple, keys, wrapper);
  await waitFor(() =>
    expect(result.current?.map(({ key }) => key).sort()).toEqual(keys.toSorted()),
  );
};

/**
 * Renders a hook that retrieves records by key, renames the first record, and waits
 * until the hook holds the new name.
 */
export const expectMultipleRename = async <K, R extends Named<K>>(
  useMultiple: UseMultiple<K, R>,
  keys: K[],
  rename: (key: K, name: string) => Promise<void>,
  wrapper: FC<PropsWithChildren>,
): Promise<void> => {
  const result = await renderMultiple(useMultiple, keys, wrapper);
  await waitFor(() => expect(result.current).toHaveLength(keys.length));
  const [key] = keys;
  const name = `renamed_${String(key)}`;
  await act(async () => await rename(key, name));
  await waitFor(() =>
    expect(result.current).toContainEqual(expect.objectContaining({ key, name })),
  );
};
