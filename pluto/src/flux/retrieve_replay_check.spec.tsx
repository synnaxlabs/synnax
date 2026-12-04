// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { createSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const Wrapper = createSynnaxWrapper({ client });

beforeAll(async () => {
  await waitFor(() => expect(client.connection.status.details.epoch).toBe(1));
});

const quiet = (): void => {};

interface Refetch {
  /** Sets the answer getCached serves. */
  setCached: (value: query.Cached<number> | undefined) => void;
  /** Reports a change to the reader's subscription. */
  notify: (value: query.Cached<number> | undefined) => void;
  /** Answers the suspended refetch. */
  answer: (value: number) => void;
  /** Fails the suspended refetch. */
  fail: (error: Error) => void;
  /** Fetches the query again, as a Suspend.refresh does. */
  refresh: () => void;
}

// Mounts a reader that shows 1, then refetches. The second retrieve suspends until
// `land` answers it. `land` runs in one act, so React replays the suspended attempt
// only after it returns. A later retrieve answers with its call count.
const renderRefetch = async (
  key: string,
  land: (r: Refetch) => Promise<void>,
): Promise<{
  utils: ReturnType<typeof render>;
  retrieve: ReturnType<typeof vi.fn>;
}> => {
  let handler: query.ChangeHandler<number> | null = null;
  let cached: query.Cached<number> | undefined;
  let answer: (value: number) => void = () => {};
  let fail: (error: Error) => void = () => {};
  const retrieve = vi.fn(async () => {
    const n = retrieve.mock.calls.length;
    if (n === 1) {
      cached = 1;
      return 1;
    }
    if (n === 2)
      return await new Promise<number>((resolve, reject) => {
        answer = resolve;
        fail = reject;
      });
    return n;
  });
  const { use, useRefresh } = Flux.createRetrieve<{ key: string }, number>({
    name: "Number",
    retrieve,
    onChange: (_, h) => {
      handler = h;
      return () => {};
    },
    getCached: () => cached,
  });
  let refresh: (q: { key: string }) => void = () => {};
  const Refresher = (): null => {
    refresh = useRefresh();
    return null;
  };
  const Display = (): ReactElement => {
    const value = use({ key });
    return <div data-testid="value">{value}</div>;
  };
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(
      <Wrapper>
        <Refresher />
        <Errors.SuspenseBoundary
          loading={<div>loading</div>}
          FallbackComponent={({ error }) => (
            <div data-testid="error">{error.message}</div>
          )}
        >
          <Display />
        </Errors.SuspenseBoundary>
      </Wrapper>,
      { onCaughtError: quiet },
    );
  });
  await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("1"));
  await act(async () => {
    cached = undefined;
    handler!(undefined);
  });
  await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(2));
  await act(async () => {
    await land({
      setCached: (v) => {
        cached = v;
      },
      notify: (v) => handler!(v),
      answer: (v) => answer(v),
      fail: (e) => fail(e),
      refresh: () => refresh({ key }),
    });
  });
  return { utils, retrieve };
};

describe("Check: a change that lands after a suspended refetch answers", () => {
  // What the reader shows, and the number of retrieve calls.
  const shown = (
    utils: ReturnType<typeof render>,
    retrieve: ReturnType<typeof vi.fn>,
  ): { value: string | null; error: string | null; fetches: number } => ({
    value: utils.queryByTestId("value")?.textContent ?? null,
    error: utils.queryByTestId("error")?.textContent ?? null,
    fetches: retrieve.mock.calls.length,
  });

  it("Should refetch when the subscription invalidates the answer before the replay", async () => {
    const { utils, retrieve } = await renderRefetch("check-invalidate", async (r) => {
      r.setCached(2);
      r.answer(2);
      await sleep.sleep(TimeSpan.ZERO);
      r.setCached(undefined);
      r.notify(undefined);
    });
    await waitFor(() =>
      expect(shown(utils, retrieve)).toEqual({ value: "3", error: null, fetches: 3 }),
    );
  });

  it("Should show a refresh that settles locally before the replay", async () => {
    const { utils, retrieve } = await renderRefetch("check-refresh", async (r) => {
      r.answer(2);
      await sleep.sleep(TimeSpan.ZERO);
      r.refresh();
      await sleep.sleep(TimeSpan.ZERO);
    });
    await waitFor(() =>
      expect(shown(utils, retrieve)).toEqual({ value: "3", error: null, fetches: 3 }),
    );
  });

  it("Should show a change that lands after the refetch fails", async () => {
    const { utils, retrieve } = await renderRefetch("check-fail", async (r) => {
      r.fail(new Error("unreachable"));
      await sleep.sleep(TimeSpan.ZERO);
      r.setCached(3);
      r.notify(3);
    });
    await waitFor(() =>
      expect(shown(utils, retrieve)).toEqual({ value: "3", error: null, fetches: 2 }),
    );
  });
});
