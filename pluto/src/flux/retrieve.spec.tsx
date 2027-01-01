// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  label,
  NotFoundError,
  query,
  UnexpectedError,
} from "@synnaxlabs/client";
import {
  createSeverableProxy,
  createTestClient,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { array, color, id, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  waitFor,
} from "@testing-library/react";
import {
  type FC,
  type PropsWithChildren,
  type ReactElement,
  startTransition,
  useRef,
  useState,
} from "react";
import { assert, beforeAll, describe, expect, it, vi } from "vitest";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { Status } from "@/status";
import { status } from "@/status/aether";
import { Synnax } from "@/synnax";
import { synnax } from "@/synnax/aether";
import { createAetherProvider, createSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const Wrapper = createSynnaxWrapper({ client });

/**
 * Renders the children in a suspense boundary that shows the loading text while they
 * suspend, and the message of an error they throw under the test ID "error".
 */
const renderInBoundary = (children: ReactElement, loading: string) =>
  render(
    <Wrapper>
      <Errors.SuspenseBoundary
        loading={<div>{loading}</div>}
        FallbackComponent={({ error }) => (
          <div data-testid="error">{error.message}</div>
        )}
      >
        {children}
      </Errors.SuspenseBoundary>
    </Wrapper>,
    { onCaughtError: quiet },
  );

// The client brings its change stream up in the background, and the connection epoch
// advance that lands with it discards every settled failure a test is holding. Let the
// advance land before the first test rather than under one.
beforeAll(async () => {
  await waitFor(() => expect(client.connection.status.details.epoch).toBe(1));
});

const quiet = (): void => {};

/** Mounts the real provider against a live cluster reached through `port`. */
const createLiveWrapper = (port: number): FC<PropsWithChildren> => {
  const AetherProvider = createAetherProvider({
    ...synnax.REGISTRY,
    ...status.REGISTRY,
  });
  const connParams = {
    ...testClientParams(),
    // The proxy listens on this machine, even when the Core runs on another.
    host: "localhost",
    port,
    // Unbounded retries: a capped breaker stops the streamer from ever reopening.
    retry: {
      baseInterval: TimeSpan.milliseconds(10),
      maxInterval: TimeSpan.milliseconds(50),
      scale: 1.5,
    },
    onRetry: quiet,
  };
  const Live = ({ children }: PropsWithChildren): ReactElement => (
    <AetherProvider>
      <Status.Aggregator log={quiet}>
        <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
      </Status.Aggregator>
    </AetherProvider>
  );
  Live.displayName = "LiveWrapper";
  return Live;
};

/**
 * Collects the errors React reports globally while `run` executes. React recovers
 * from a corrupt hook order by re-rendering the root synchronously, so the render
 * still produces the right DOM and only the report proves the defect.
 */
const captureUncaught = async (run: () => Promise<void>): Promise<Error[]> => {
  const caught: Error[] = [];
  const onError = (event: ErrorEvent) => {
    caught.push(event.error);
    event.preventDefault();
  };
  window.addEventListener("error", onError);
  try {
    await run();
  } finally {
    window.removeEventListener("error", onError);
  }
  return caught;
};

describe("use", () => {
  it("suspends until the retrieve resolves, then returns the value", async () => {
    let resolveRetrieve: (value: number) => void = () => {};
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve: () =>
        new Promise<number>((resolve) => {
          resolveRetrieve = resolve;
        }),
    });

    const Display = (): ReactElement => {
      const value = use({ key: "first-test" });
      return <div data-testid="value">{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading-1</div>}>
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    expect(utils.queryByText("loading-1")).toBeTruthy();
    expect(utils.queryByTestId("value")).toBeNull();

    await act(async () => {
      resolveRetrieve(42);
    });

    expect(utils.queryByTestId("value")?.textContent).toBe("42");
  });

  it("dedupes concurrent reads of the same query", async () => {
    let resolveRetrieve: (value: number) => void = () => {};
    const retrieve = vi.fn(
      () =>
        new Promise<number>((resolve) => {
          resolveRetrieve = resolve;
        }),
    );
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "dedupe-test" });
      return <div>{value}</div>;
    };

    await act(async () => {
      render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading-2</div>}>
            <Display />
            <Display />
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    expect(retrieve).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveRetrieve(7);
    });
  });

  it("routes a thrown error to the error fallback", async () => {
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve: async () => {
        throw new Error("boom");
      },
    });

    const Display = (): ReactElement => {
      const value = use({ key: "error-test" });
      return <div>{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = renderInBoundary(<Display />, "loading-3");
    });

    // Drain microtasks so the rejected promise propagates to the error boundary.
    await act(async () => {
      await Promise.resolve();
    });

    expect(utils.queryByTestId("error")?.textContent).toBe("Failed to retrieve Number");
  });

  it("routes a rejection to the error fallback without refetching when the query is domain-cached", async () => {
    const retrieve = vi.fn(async (): Promise<number> => {
      throw new Error("boom");
    });
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      getCached: () => undefined,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "cached-error-test" });
      return <div>{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = renderInBoundary(<Display />, "loading-cached-error");
    });

    await act(async () => {
      await Promise.resolve();
    });

    expect(utils.queryByTestId("error")?.textContent).toBe("Failed to retrieve Number");
    expect(retrieve).toHaveBeenCalledTimes(1);
  });

  it("resolves synchronously without suspending when the cache hits", async () => {
    const retrieve = vi.fn(async () => 99);
    const cached: query.Cached<number> = 42;
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      getCached: () => cached,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "cached-hit" });
      return <div data-testid="value">{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading-cached</div>}>
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    expect(utils.queryByText("loading-cached")).toBeNull();
    expect(utils.queryByTestId("value")?.textContent).toBe("42");
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("falls through to the async retrieve when the cache misses", async () => {
    let resolveRetrieve: (value: number) => void = () => {};
    let cached: query.Cached<number> | undefined;
    const retrieve = vi.fn(
      () =>
        new Promise<number>((resolve) => {
          resolveRetrieve = (value) => {
            cached = value;
            resolve(value);
          };
        }),
    );
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      onChange: () => () => {},
      getCached: () => cached,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "cached-miss" });
      return <div data-testid="value">{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading-miss</div>}>
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    expect(utils.queryByText("loading-miss")).toBeTruthy();
    expect(retrieve).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveRetrieve(7);
    });

    expect(utils.queryByTestId("value")?.textContent).toBe("7");
  });

  it("refetches when the subscription reports an invalidated answer", async () => {
    let capturedHandler: query.ChangeHandler<number> | null = null;
    let cached: query.Cached<number> | undefined;
    const retrieve = vi.fn(async () => {
      const value = retrieve.mock.calls.length;
      cached = value;
      return value;
    });
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      onChange: (_, handler) => {
        capturedHandler = handler;
        return () => {};
      },
      getCached: () => cached,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "invalidate-test" });
      return <div data-testid="value">{value}</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading</div>}>
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("1"));

    await act(async () => {
      cached = undefined;
      capturedHandler!(undefined);
    });

    await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("2"));
    expect(retrieve).toHaveBeenCalledTimes(2);
  });

  describe("a change that lands after a suspended refetch answers", () => {
    // Refetches, then lands `change` after the refetch answers with 2 and before React
    // renders the hook with that answer. Each later fetch waits for its answer.
    const renderChangeAfterRefetch = async (
      key: string,
      change: query.Cached<number> | undefined,
    ) => {
      let capturedHandler: query.ChangeHandler<number> | null = null;
      let cached: query.Cached<number> | undefined;
      const answers: ((value: number) => void)[] = [];
      const retrieve = vi.fn(async () => {
        if (retrieve.mock.calls.length === 1) {
          cached = 1;
          return 1;
        }
        return await new Promise<number>((resolve) => {
          answers.push((value) => {
            cached = value;
            resolve(value);
          });
        });
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        onChange: (_, handler) => {
          capturedHandler = handler;
          return () => {};
        },
        getCached: () => cached,
      });

      const Display = (): ReactElement => {
        const value = use({ key });
        return <div data-testid="value">{value}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = renderInBoundary(<Display />, "loading");
      });
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("1"));

      await act(async () => {
        cached = undefined;
        capturedHandler!(undefined);
      });
      await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(2));

      await act(async () => {
        answers[0](2);
        await sleep.sleep(TimeSpan.ZERO);
        cached = change;
        capturedHandler!(change);
      });
      return { utils, retrieve, answers };
    };

    it("shows the change", async () => {
      const { utils } = await renderChangeAfterRefetch("change-after-refetch", 3);
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("3"));
    });

    it("refetches for an invalidation", async () => {
      const { utils, retrieve, answers } = await renderChangeAfterRefetch(
        "invalidate-after-refetch",
        undefined,
      );
      await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(3));
      await act(async () => answers[1](3));
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("3"));
      expect(retrieve).toHaveBeenCalledTimes(3);
    });

    it("throws a deleted error for a delete", async () => {
      const { utils } = await renderChangeAfterRefetch(
        "delete-after-refetch",
        new query.Deleted<number>(2, TimeStamp.now()),
      );
      await waitFor(() =>
        expect(utils.queryByTestId("error")?.textContent).toBe("Number was deleted"),
      );
    });
  });

  describe("suspended mount replay", () => {
    // The reader renders a hook after the read, whose slot only exists if the
    // replayed attempt resumes through the same `use` call it suspended on. The
    // mount goes through a transition: a concurrent render is what lets React
    // replay the suspended attempt instead of re-mounting it from scratch.
    const mountThroughTransition = async (
      use: (query: { key: string }) => number,
      key: string,
    ): Promise<Error[]> => {
      const Display = (): ReactElement => {
        const value = use({ key });
        useRef(null);
        return <div data-testid="value">{`n=${value}`}</div>;
      };
      const Harness = (): ReactElement => {
        const [mounted, setMounted] = useState(false);
        return (
          <>
            <button
              data-testid="mount"
              onClick={() => startTransition(() => setMounted(true))}
            />
            <Errors.SuspenseBoundary loading={<div>loading</div>}>
              {mounted && <Display />}
            </Errors.SuspenseBoundary>
          </>
        );
      };
      return await captureUncaught(async () => {
        let utils!: ReturnType<typeof render>;
        await act(async () => {
          utils = render(
            <Wrapper>
              <Harness />
            </Wrapper>,
          );
        });
        await act(async () => {
          fireEvent.click(utils.getByTestId("mount"));
        });
        await waitFor(() =>
          expect(utils.queryByTestId("value")?.textContent).toBe("n=7"),
        );
      });
    };

    it("keeps the caller's hook order when the answer lands in the domain cache", async () => {
      let cached: number | undefined;
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => {
          cached = 7;
          return cached;
        },
        getCached: () => cached,
      });
      expect(await mountThroughTransition(use, "replay-domain-cached")).toEqual([]);
    });

    it("keeps the caller's hook order when the answer settles locally", async () => {
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 7,
      });
      expect(await mountThroughTransition(use, "replay-settled")).toEqual([]);
    });

    it("should replay a cached read that comes before a suspending read", async () => {
      const { use: useCached } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 3,
        getCached: () => 3,
      });
      const { use: useFetched } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 4,
      });
      const useBoth = ({ key }: { key: string }): number =>
        useCached({ key }) + useFetched({ key });
      expect(await mountThroughTransition(useBoth, "replay-cached-first")).toEqual([]);
    });

    it("should replay a settled read that comes before a suspending read", async () => {
      const { use: useSettled } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 7,
      });
      const { use: useFetched } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 0,
      });
      const key = "replay-settled-first";
      expect(await mountThroughTransition(useSettled, key)).toEqual([]);
      cleanup();
      const useBoth = (q: { key: string }): number => useSettled(q) + useFetched(q);
      expect(await mountThroughTransition(useBoth, key)).toEqual([]);
    });

    it("should replay a cached ensure that comes before a suspending read", async () => {
      const { useEnsure } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 3,
        getCached: () => 3,
      });
      const { use: useFetched } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: async () => 7,
      });
      const useBoth = (q: { key: string }): number => {
        useEnsure(q);
        return useFetched(q);
      };
      expect(await mountThroughTransition(useBoth, "replay-ensure-first")).toEqual([]);
    });
  });

  describe("suspended mount retry", () => {
    // A mount outside a transition commits the fallback and discards its suspended
    // attempt. The retry mounts a new component that finds the answer cached. The
    // mount runs outside act, which would otherwise replay the attempt in place.
    const mountWithFallback = async (domainCached: boolean): Promise<unknown[][]> => {
      let cached: number | undefined;
      let resolveRetrieve: ((value: number) => void) | undefined;
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve: () =>
          new Promise<number>((resolve) => {
            resolveRetrieve = (value) => {
              if (domainCached) cached = value;
              resolve(value);
            };
          }),
        getCached: () => cached,
      });
      const key = id.create();
      const Display = (): ReactElement => <div data-testid="value">{use({ key })}</div>;
      let mount: () => void = () => {};
      const Harness = (): ReactElement => {
        const [mounted, setMounted] = useState(false);
        mount = () => setMounted(true);
        return (
          <Errors.SuspenseBoundary loading={<div>loading</div>}>
            {mounted && <Display />}
          </Errors.SuspenseBoundary>
        );
      };
      const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
      try {
        const utils = render(
          <Wrapper>
            <Harness />
          </Wrapper>,
        );
        mount();
        await waitFor(() => expect(utils.queryByText("loading")).toBeTruthy());
        resolveRetrieve?.(7);
        await waitFor(() =>
          expect(utils.queryByTestId("value")?.textContent).toBe("7"),
        );
        return consoleError.mock.calls;
      } finally {
        consoleError.mockRestore();
      }
    };

    it("reads the domain-cached answer without a conditional use", async () => {
      expect(await mountWithFallback(true)).toEqual([]);
    });

    it("reads the locally settled answer without a conditional use", async () => {
      expect(await mountWithFallback(false)).toEqual([]);
    });
  });

  describe("equal", () => {
    interface Harness {
      utils: ReturnType<typeof render>;
      seen: number[][];
      push: (next: number[]) => Promise<void>;
    }

    // getCached builds a fresh array on every call, the way a query projecting a
    // cached record down to a narrower shape does. That is the shape `equal` exists
    // to make usable: without it useSyncExternalStore never settles.
    const renderProjection = async (key: string): Promise<Harness> => {
      let source: number[] = [1, 2];
      let handler: query.ChangeHandler<number[]> | null = null;
      const { use } = Flux.createRetrieve<{ key: string }, number[]>({
        name: "Numbers",
        retrieve: async () => [...source],
        onChange: (_, h) => {
          handler = h;
          return () => {};
        },
        getCached: () => [...source],
        equal: array.equal,
      });

      const seen: number[][] = [];
      const Display = (): ReactElement => {
        const value = use({ key });
        seen.push(value);
        return <div data-testid="value">{value.join(",")}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={null}
              FallbackComponent={({ error }) => (
                <div data-testid="error">{error.message}</div>
              )}
            >
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
        );
      });
      return {
        utils,
        seen,
        push: async (next) => {
          await act(async () => {
            source = next;
            handler?.([...next]);
          });
        },
      };
    };

    it("makes a query that rebuilds its answer on every read renderable", async () => {
      const { utils, seen } = await renderProjection("equal-stable");
      // Without the comparator this shape spins useSyncExternalStore until React
      // gives up with a max-update-depth error, and the boundary eats the tree.
      expect(utils.queryByTestId("error")).toBeNull();
      expect(utils.queryByTestId("value")?.textContent).toEqual("1,2");
      expect(seen.length).toEqual(1);
    });

    it("hands back the previous answer when the next one compares equal", async () => {
      const { utils, seen, push } = await renderProjection("equal-hold");
      const before = seen.at(-1);
      const renders = seen.length;

      await push([1, 2]);

      expect(utils.queryByTestId("error")).toBeNull();
      expect(seen.length).toEqual(renders);
      expect(seen.at(-1)).toBe(before);
    });

    it("hands back the next answer when it compares unequal", async () => {
      const { utils, seen, push } = await renderProjection("equal-change");
      const before = seen.at(-1);

      await push([1, 2, 3]);

      expect(seen.at(-1)).not.toBe(before);
      expect(utils.queryByTestId("value")?.textContent).toEqual("1,2,3");
    });

    it("still throws a deleted error for a tombstoned answer", async () => {
      const tombstone = new query.Deleted<number[]>([1, 2], TimeStamp.now());
      const { use } = Flux.createRetrieve<{ key: string }, number[]>({
        name: "Numbers",
        retrieve: async () => [1, 2],
        onChange: () => () => {},
        getCached: () => tombstone,
        equal: array.equal,
      });

      const Display = (): ReactElement => {
        const value = use({ key: "equal-deleted" });
        return <div data-testid="value">{value.join(",")}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={null}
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

      expect(utils.queryByTestId("error")?.textContent).toEqual("Numbers was deleted");
    });

    it("still refetches when the subscription invalidates the answer", async () => {
      let cached: query.Cached<number[]> | undefined;
      let handler: query.ChangeHandler<number[]> | null = null;
      const retrieve = vi.fn(async () => {
        cached = [retrieve.mock.calls.length];
        return cached;
      });
      const { use } = Flux.createRetrieve<{ key: string }, number[]>({
        name: "Numbers",
        retrieve,
        onChange: (_, h) => {
          handler = h;
          return () => {};
        },
        getCached: () => cached,
        equal: array.equal,
      });

      const Display = (): ReactElement => {
        const value = use({ key: "equal-invalidate" });
        return <div data-testid="value">{value.join(",")}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary loading={null}>
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
        );
      });
      await waitFor(() =>
        expect(utils.queryByTestId("value")?.textContent).toEqual("1"),
      );

      await act(async () => {
        cached = undefined;
        handler?.(undefined);
      });

      await waitFor(() =>
        expect(utils.queryByTestId("value")?.textContent).toEqual("2"),
      );
      expect(retrieve).toHaveBeenCalledTimes(2);
    });

    it("passes the cached answer straight through when no comparator is given", async () => {
      const cached = [4, 5];
      const { use } = Flux.createRetrieve<{ key: string }, number[]>({
        name: "Numbers",
        retrieve: async () => [],
        getCached: () => cached,
      });

      const seen: number[][] = [];
      const Display = (): ReactElement => {
        seen.push(use({ key: "no-equal" }));
        return <div data-testid="value">{seen[seen.length - 1].join(",")}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary loading={null}>
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
        );
      });

      expect(utils.queryByTestId("value")?.textContent).toEqual("4,5");
      expect(seen.at(-1)).toBe(cached);
    });

    it("settles a composed answer when no comparator is given", async () => {
      const source = [4, 5];
      const { use } = Flux.createRetrieve<{ key: string }, number[]>({
        name: "Numbers",
        retrieve: async () => [...source],
        onChange: () => () => {},
        getCached: () => [...source],
      });

      const seen: number[][] = [];
      const Display = (): ReactElement => {
        const value = use({ key: "no-equal-composed" });
        seen.push(value);
        return <div data-testid="value">{value.join(",")}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary loading={null}>
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
        );
      });

      expect(utils.queryByTestId("value")?.textContent).toEqual("4,5");
      expect(seen.length).toBeLessThan(10);
      expect(seen.at(-1)).toBe(seen[0]);
    });
  });

  describe("unreachable retry", () => {
    interface Harness {
      utils: ReturnType<typeof render>;
      retrieve: ReturnType<typeof vi.fn>;
    }

    // Renders a suspending read whose fetch fails with a dead connection for its first
    // `failures` attempts, then answers with 7.
    const renderUnreachable = async (
      key: string,
      failures: number,
      cause: () => Error = () => new DisconnectedError(),
    ): Promise<Harness> => {
      let attempts = 0;
      const retrieve = vi.fn(async (): Promise<number> => {
        attempts += 1;
        if (attempts <= failures) throw cause();
        return 7;
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        retryUnreachable: true,
      });
      const Display = (): ReactElement => {
        const value = use({ key });
        return <div data-testid="value">{value}</div>;
      };
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = renderInBoundary(<Display />, "waiting");
      });
      return { utils, retrieve };
    };

    it("resolves once a retry reaches the Core", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const { utils, retrieve } = await renderUnreachable("retry-reached", 2);
        expect(utils.queryByText("waiting")).toBeTruthy();

        await act(async () => {
          await vi.advanceTimersByTimeAsync(TimeSpan.seconds(2).milliseconds);
        });

        expect(utils.queryByTestId("value")?.textContent).toBe("7");
        expect(retrieve).toHaveBeenCalledTimes(3);
      } finally {
        vi.useRealTimers();
      }
    });

    it("settles the failure once the attempts run out", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const { utils, retrieve } = await renderUnreachable("retry-exhausted", 10);

        await act(async () => {
          await vi.advanceTimersByTimeAsync(TimeSpan.seconds(5).milliseconds);
        });

        expect(utils.queryByTestId("error")?.textContent).toBe(
          "Failed to retrieve Number",
        );
        expect(retrieve).toHaveBeenCalledTimes(4);
      } finally {
        vi.useRealTimers();
      }
    });

    it("settles a failure the Core answered with, without retrying", async () => {
      const { utils, retrieve } = await renderUnreachable(
        "retry-answered",
        1,
        () => new UnexpectedError("boom"),
      );
      await waitFor(() =>
        expect(utils.queryByTestId("error")?.textContent).toBe(
          "Failed to retrieve Number",
        ),
      );
      expect(retrieve).toHaveBeenCalledTimes(1);
    });
  });

  describe("not-found wait", () => {
    interface Harness {
      utils: ReturnType<typeof render>;
      retrieve: ReturnType<typeof vi.fn>;
      push: (result: query.Cached<number> | undefined) => void;
    }

    // Renders a suspending read whose fetch rejects with NotFoundError while
    // the domain cache is empty, so the read enters the pending wait.
    const renderNotFound = async (key: string): Promise<Harness> => {
      let cached: query.Cached<number> | undefined;
      let handler: query.ChangeHandler<number> | null = null;
      const retrieve = vi.fn(async (): Promise<number> => {
        throw new NotFoundError("no such number");
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        onChange: (_, h) => {
          handler = h;
          return () => {};
        },
        getCached: () => cached,
        awaitCreation: true,
      });

      const Display = (): ReactElement => {
        const value = use({ key });
        return <div data-testid="value">{value}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={<div>waiting</div>}
              FallbackComponent={({ error, resetErrorBoundary }) => (
                <>
                  <div data-testid="error">{error.message}</div>
                  <button data-testid="reset" onClick={resetErrorBoundary}>
                    reset
                  </button>
                </>
              )}
            >
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
          { onCaughtError: quiet },
        );
      });
      return {
        utils,
        retrieve,
        push: (result) => {
          cached = result;
          handler?.(result);
        },
      };
    };

    it("stays suspended on not-found and resolves when the document appears", async () => {
      const { utils, push } = await renderNotFound("nf-wait");
      expect(utils.queryByText("waiting")).toBeTruthy();
      expect(utils.queryByTestId("error")).toBeNull();

      await act(async () => {
        push(21);
      });

      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("21"));
    });

    it("rejects with the not-found error after the wait expires, without refetching", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const { utils, retrieve } = await renderNotFound("nf-timeout");
        expect(utils.queryByText("waiting")).toBeTruthy();

        await act(async () => {
          vi.advanceTimersByTime(TimeSpan.seconds(6).milliseconds);
          await Promise.resolve();
        });

        expect(utils.queryByTestId("error")?.textContent).toBe(
          "Failed to retrieve Number",
        );
        expect(retrieve).toHaveBeenCalledTimes(1);
      } finally {
        vi.useRealTimers();
      }
    });

    it("refetches after the settled not-found is invalidated", async () => {
      let cached: query.Cached<number> | undefined;
      let found = false;
      const retrieve = vi.fn(async (): Promise<number> => {
        if (!found) throw new NotFoundError("no such number");
        cached = 42;
        return 42;
      });
      const { use, useInvalidate } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        onChange: () => () => {},
        getCached: () => cached,
        awaitCreation: true,
      });
      const Display = (): ReactElement => (
        <div data-testid="value">{use({ key: "invalidate" })}</div>
      );
      const Retry = ({ onRetry }: { onRetry: () => void }): ReactElement => {
        const invalidate = useInvalidate();
        return (
          <button
            data-testid="retry"
            onClick={() => {
              invalidate({ key: "invalidate" });
              onRetry();
            }}
          >
            retry
          </button>
        );
      };
      let utils!: ReturnType<typeof render>;
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        await act(async () => {
          utils = render(
            <Wrapper>
              <Errors.SuspenseBoundary
                loading={<div>waiting</div>}
                FallbackComponent={({ resetErrorBoundary }) => (
                  <Retry onRetry={resetErrorBoundary} />
                )}
              >
                <Display />
              </Errors.SuspenseBoundary>
            </Wrapper>,
            { onCaughtError: quiet },
          );
        });
        await act(async () => {
          vi.advanceTimersByTime(TimeSpan.seconds(6).milliseconds);
          await Promise.resolve();
        });
      } finally {
        vi.useRealTimers();
      }
      expect(utils.queryByTestId("retry")).toBeTruthy();
      expect(retrieve).toHaveBeenCalledTimes(1);
      found = true;
      await act(async () => {
        fireEvent.click(utils.getByTestId("retry"));
      });
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("42"));
      expect(retrieve).toHaveBeenCalledTimes(2);
    });

    it("stays on the settled not-found when the boundary resets without invalidating", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      let utils!: ReturnType<typeof render>;
      let retrieve!: ReturnType<typeof vi.fn>;
      try {
        const harness = await renderNotFound("nf-reset-only");
        utils = harness.utils;
        retrieve = harness.retrieve;
        await act(async () => {
          vi.advanceTimersByTime(TimeSpan.seconds(6).milliseconds);
          await Promise.resolve();
        });
      } finally {
        vi.useRealTimers();
      }
      await act(async () => {
        fireEvent.click(utils.getByTestId("reset"));
      });
      expect(utils.queryByTestId("reset")).toBeTruthy();
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("rejects with a deleted error when a tombstone arrives during the wait", async () => {
      const { utils, push } = await renderNotFound("nf-tombstone");
      expect(utils.queryByText("waiting")).toBeTruthy();

      await act(async () => {
        push(new query.Deleted(3, TimeStamp.now()));
      });

      await waitFor(() =>
        expect(utils.queryByTestId("error")?.textContent).toBe("Number was deleted"),
      );
    });

    it("tears down the subscription when it delivers a tombstone synchronously", async () => {
      const tombstone = new query.Deleted<number>(3, TimeStamp.now());
      let cached: query.Cached<number> | undefined;
      const disconnect = vi.fn();
      const retrieve = vi.fn(async (): Promise<number> => {
        throw new NotFoundError("no such number");
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        // A row tombstoned between the failed fetch and the subscription
        // mounting answers during onChange itself, so the handler fires
        // before the destructor is returned.
        onChange: (_, h) => {
          cached = tombstone;
          h(tombstone);
          return disconnect;
        },
        getCached: () => cached,
        awaitCreation: true,
      });

      const Display = (): ReactElement => {
        const value = use({ key: "nf-sync-tombstone" });
        return <div data-testid="value">{value}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = renderInBoundary(<Display />, "waiting");
      });

      await waitFor(() =>
        expect(utils.queryByTestId("error")?.textContent).toBe("Number was deleted"),
      );
      expect(disconnect).toHaveBeenCalled();
    });

    it("settles a not-found immediately when the query has no subscription", async () => {
      const retrieve = vi.fn(async (): Promise<number> => {
        throw new NotFoundError("no such number");
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        getCached: () => undefined,
        awaitCreation: true,
      });

      const Display = (): ReactElement => {
        const value = use({ key: "nf-unsubscribed" });
        return <div>{value}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = renderInBoundary(<Display />, "waiting");
      });

      await act(async () => {
        await Promise.resolve();
      });

      expect(utils.queryByTestId("error")?.textContent).toBe(
        "Failed to retrieve Number",
      );
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("settles a not-found immediately when the query does not await creation", async () => {
      const retrieve = vi.fn(async (): Promise<number> => {
        throw new NotFoundError("no such number");
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        onChange: () => () => {},
        getCached: () => undefined,
      });

      const Display = (): ReactElement => {
        const value = use({ key: "nf-no-await" });
        return <div>{value}</div>;
      };

      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = renderInBoundary(<Display />, "waiting");
      });

      await act(async () => {
        await Promise.resolve();
      });

      expect(utils.queryByTestId("error")?.textContent).toBe(
        "Failed to retrieve Number",
      );
      expect(retrieve).toHaveBeenCalledTimes(1);
    });
  });

  it("refetches a read that failed during an outage once the connection returns", async () => {
    const proxy = await createSeverableProxy();
    let mounted: ReturnType<typeof render> | undefined;
    try {
      const [first, second] = await client.labels.create([
        { name: `first-${id.create()}`, color: { type: "fixed", value: "#000000" } },
        { name: `second-${id.create()}`, color: { type: "fixed", value: "#000000" } },
      ]);
      const { use } = Flux.createRetrieve<{ key: string }, string>({
        name: "Label",
        retrieve: async ({ client, query }) =>
          (await client.labels.retrieve(query.key)).name,
      });
      const Display = ({ labelKey }: { labelKey: string }): ReactElement => (
        <div>{use({ key: labelKey })}</div>
      );
      const Live = createLiveWrapper(proxy.port);
      const tree = (labelKey: string): ReactElement => (
        <Live>
          <Errors.SuspenseBoundary
            loading={<div>loading</div>}
            FallbackComponent={() => <div data-testid="error">failed</div>}
          >
            <Display labelKey={labelKey} />
          </Errors.SuspenseBoundary>
        </Live>
      );

      // The first read opens the change stream, which is what advances the epoch
      // once the connection returns.
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(tree(first.key), { onCaughtError: quiet });
      });
      mounted = utils;
      await waitFor(() => expect(utils.getByText(first.name)).toBeTruthy());

      // The second label was never read, so it cannot be served from the cache.
      await proxy.sever();
      await act(async () => utils.rerender(tree(second.key)));
      await waitFor(() => expect(utils.getByTestId("error")).toBeTruthy());

      await proxy.restore();
      await waitFor(() => expect(utils.getByText(second.name)).toBeTruthy(), {
        timeout: 20000,
      });
    } finally {
      // Close the client before the port dies, or its unbounded reconnect loop
      // churns against a dead proxy and logs into whatever test runs next.
      mounted?.unmount();
      await proxy.close();
    }
  }, 30000);

  describe("a settled failure that the cache serves later", () => {
    it("fetches again at a gap in the cache that filled with no reader mounted", async () => {
      let cached: number | undefined;
      let fail = true;
      const handlers = new Set<query.ChangeHandler<number>>();
      const retrieve = vi.fn(async (): Promise<number> => {
        if (fail) throw new Error("boom");
        return 9;
      });
      const { use } = Flux.createRetrieve<{ key: string }, number>({
        name: "Number",
        retrieve,
        onChange: (_, h) => {
          handlers.add(h);
          return () => handlers.delete(h);
        },
        getCached: () => cached,
      });
      const push = (next: number | undefined): void => {
        cached = next;
        handlers.forEach((h) => h(next));
      };
      const Display = (): ReactElement => (
        <div data-testid="value">{use({ key: "served-after-failure" })}</div>
      );
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={<div>loading</div>}
              FallbackComponent={({ error, resetErrorBoundary }) => (
                <>
                  <div data-testid="error">{error.message}</div>
                  <button data-testid="reset" onClick={resetErrorBoundary}>
                    reset
                  </button>
                </>
              )}
            >
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
          { onCaughtError: quiet },
        );
      });
      await waitFor(() => expect(utils.queryByTestId("error")).toBeTruthy());
      expect(handlers.size).toBe(0);
      fail = false;
      push(5);
      await act(async () => fireEvent.click(utils.getByTestId("reset")));
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("5"));
      await act(async () => push(undefined));
      expect(utils.queryByTestId("error")).toBeNull();
      await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("9"));
      expect(retrieve).toHaveBeenCalledTimes(2);
    });
  });
});

describe("useEnsure", () => {
  it("throws when no client is connected", () => {
    const retrieve = vi.fn(async () => 5);
    const { useEnsure } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
    });
    expect(() =>
      renderHook(() => useEnsure({ key: "ensure-disconnected" }), {
        wrapper: createSynnaxWrapper({ client: null }),
      }),
    ).toThrow(new DisconnectedError("Cannot retrieve Number: no Core connected"));
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("does not suspend when the cache hits", async () => {
    const retrieve = vi.fn(async () => 5);
    const { useEnsure } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      getCached: () => 5,
    });

    const Display = (): ReactElement => {
      useEnsure({ key: "ensure-cached" });
      return <div data-testid="ready">ready</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary loading={<div>loading-ensure</div>}>
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
      );
    });

    expect(utils.queryByText("loading-ensure")).toBeNull();
    expect(utils.queryByTestId("ready")).toBeTruthy();
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("routes a rejection to the error fallback without refetching when the query is domain-cached", async () => {
    const retrieve = vi.fn(async (): Promise<number> => {
      throw new Error("boom");
    });
    const { useEnsure } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      getCached: () => undefined,
    });

    const Display = (): ReactElement => {
      useEnsure({ key: "ensure-error" });
      return <div data-testid="ready">ready</div>;
    };

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = renderInBoundary(<Display />, "loading-ensure-error");
    });

    await act(async () => {
      await Promise.resolve();
    });

    expect(utils.queryByTestId("error")?.textContent).toBe("Failed to retrieve Number");
    expect(retrieve).toHaveBeenCalledTimes(1);
  });

  it("passes a change that lands after the fetch fails, before the replay", async () => {
    const cached = new Map<string, number>([["a", 1]]);
    let fail: (error: Error) => void = () => {};
    const retrieve = vi.fn(
      async () =>
        await new Promise<number>((_, reject) => {
          fail = reject;
        }),
    );
    const { useEnsure } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve,
      getCached: ({ query: { key } }) => cached.get(key),
    });
    const Display = ({ k }: { k: string }): ReactElement => {
      useEnsure({ key: k });
      return <div data-testid="value">{k}</div>;
    };
    const tree = (k: string): ReactElement => (
      <Wrapper>
        <Errors.SuspenseBoundary
          loading={<div>loading</div>}
          FallbackComponent={({ error }) => (
            <div data-testid="error">{error.message}</div>
          )}
        >
          <Display k={k} />
        </Errors.SuspenseBoundary>
      </Wrapper>
    );
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(tree("a"), { onCaughtError: quiet });
    });
    expect(utils.queryByTestId("value")?.textContent).toBe("a");
    await act(async () => {
      utils.rerender(tree("b"));
    });
    await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(1));
    await act(async () => {
      fail(new Error("boom"));
      await sleep.sleep(TimeSpan.ZERO);
      cached.set("b", 3);
    });
    await waitFor(() => expect(utils.queryByTestId("value")?.textContent).toBe("b"));
    expect(utils.queryByTestId("error")).toBeNull();
    expect(retrieve).toHaveBeenCalledTimes(1);
  });
});

describe("use connection changes", () => {
  it("surfaces a disconnect that lands after the read resolved", async () => {
    const { use } = Flux.createRetrieve<{ key: string }, number>({
      name: "Number",
      retrieve: async () => 42,
    });

    const Display = (): ReactElement => {
      const value = use({ key: "disconnect-test" });
      const label = `value-${value}`;
      return <div data-testid="value">{label}</div>;
    };

    const Harness = ({ connected }: { connected: boolean }): ReactElement => (
      <Wrapper>
        <Synnax.TestProvider client={connected ? client : null}>
          <Errors.SuspenseBoundary
            loading={<div>loading</div>}
            FallbackComponent={({ error }) => (
              <div data-testid="error">{error.message}</div>
            )}
          >
            <Display />
          </Errors.SuspenseBoundary>
        </Synnax.TestProvider>
      </Wrapper>
    );

    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(<Harness connected />, { onCaughtError: quiet });
    });
    await waitFor(() =>
      expect(utils.queryByTestId("value")?.textContent).toBe("value-42"),
    );

    await act(async () => {
      utils.rerender(<Harness connected={false} />);
    });
    expect(utils.queryByTestId("error")?.textContent).toContain("no Core connected");
  });
});

describe("useTombstone", () => {
  it("reads a deletion as a value and clears it once the record returns", async () => {
    const name = `Tombstone Label ${id.create()}`;
    const lbl = await client.labels.create({
      name,
      color: { type: "fixed", value: color.construct("#000000") },
    });
    let cached: query.Cached<label.Label> | undefined = lbl;
    let handler: query.ChangeHandler<label.Label> | null = null;
    const { useTombstone } = Flux.createRetrieve<{ key: label.Key }, label.Label>({
      name: "Resource",
      retrieve: async ({ client, query: { key } }) => await client.labels.retrieve(key),
      onChange: (_, h) => {
        handler = h;
        return () => {};
      },
      getCached: () => cached,
    });

    const { result } = renderHook(() => useTombstone({ key: lbl.key }), {
      wrapper: Wrapper,
    });
    expect(result.current).toBeNull();

    act(() => {
      cached = new query.Deleted(lbl, TimeStamp.now());
      handler?.(cached);
    });
    expect(result.current?.name).toEqual(name);

    // The restore heals the read on its own: no boundary reset, no refetch.
    act(() => {
      cached = lbl;
      handler?.(cached);
    });
    expect(result.current).toBeNull();
  });
});

describe("useRead", () => {
  interface Data {
    name: string;
  }

  const LIVE: Data = { name: "cached" };

  const renderRead = (getCached?: () => query.Cached<Data> | undefined) => {
    const retrieve = vi.fn(async (): Promise<Data> => ({ name: "fetched" }));
    const { useRead } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
      onChange: () => () => {},
      getCached,
    });
    const hook = renderHook(() => useRead({ key: "a" }), {
      wrapper: Wrapper,
      onCaughtError: quiet,
    });
    return { ...hook, retrieve };
  };

  it("reads the answer that the cache holds at the call, without a fetch", () => {
    const cache: { answer?: Data } = {};
    const { result, retrieve } = renderRead(() => cache.answer);
    expect(result.current()).toBeUndefined();
    cache.answer = LIVE;
    expect(result.current()).toBe(LIVE);
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("returns undefined for a deleted answer", () => {
    const { result } = renderRead(() => new query.Deleted(LIVE, TimeStamp.now()));
    expect(result.current()).toBeUndefined();
  });

  it("keeps the reader's identity across renders of an equal query", () => {
    const { result, rerender } = renderRead(() => LIVE);
    const read = result.current;
    rerender();
    expect(result.current).toBe(read);
  });

  it("throws for a definition with no cache", () => {
    expect(() => renderRead()).toThrow("Cannot read Resource: no getCached defined.");
  });
});

describe("createSelector", () => {
  interface Data {
    name: string;
    value: number;
  }

  interface Harness {
    retrieve: ReturnType<typeof vi.fn<() => Promise<Data>>>;
    set: (next: query.Cached<Data> | undefined, error?: Error) => void;
    createSelector: Flux.CreateSelector<{ key: string }, Data>;
  }

  const createHarness = (initial?: query.Cached<Data>): Harness => {
    let cached = initial;
    let handler: query.ChangeHandler<Data> | undefined;
    const retrieve = vi.fn(async (): Promise<Data> => ({ name: "fetched", value: 0 }));
    const { createSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
      onChange: (_, h) => {
        handler = h;
        return () => {};
      },
      getCached: () => cached,
    });
    return {
      retrieve,
      createSelector,
      set: (next, error) => {
        cached = next;
        handler?.(next, error);
      },
    };
  };

  it("returns the selected slice of the cached answer without fetching", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current).toEqual("cached");
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("throws NotFoundError on a cold miss instead of suspending", async () => {
    const harness = createHarness();
    const useName = harness.createSelector((data) => data.name);
    const Display = (): ReactElement => <div>{useName({ key: "a" })}</div>;
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary
            loading={<div>loading-select</div>}
            FallbackComponent={({ error }) => (
              <div data-testid="error">
                {NotFoundError.matches(error) ? "not-found" : "other"}
              </div>
            )}
          >
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
        { onCaughtError: quiet },
      );
    });
    expect(utils.queryByText("loading-select")).toBeNull();
    expect(utils.queryByTestId("error")?.textContent).toEqual("not-found");
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("throws DeletedError when the cached answer is a tombstone", async () => {
    const harness = createHarness(
      new query.Deleted<Data>({ name: "corpse", value: 1 }, TimeStamp.now()),
    );
    const useName = harness.createSelector((data) => data.name);
    const Display = (): ReactElement => <div>{useName({ key: "a" })}</div>;
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary
            loading={null}
            FallbackComponent={({ error }) => (
              <div data-testid="error">
                {Flux.DeletedError.matches(error) ? "deleted" : "other"}
              </div>
            )}
          >
            <Display />
          </Errors.SuspenseBoundary>
        </Wrapper>,
        { onCaughtError: quiet },
      );
    });
    expect(utils.queryByTestId("error")?.textContent).toEqual("deleted");
  });

  it("throws DisconnectedError when no client is connected", async () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createSelector((data) => data.name);
    const Display = (): ReactElement => <div>{useName({ key: "a" })}</div>;
    const NullWrapper = createSynnaxWrapper({ client: null });
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <NullWrapper>
          <Errors.SuspenseBoundary
            loading={null}
            FallbackComponent={({ error }) => (
              <div data-testid="error">
                {DisconnectedError.matches(error) ? "disconnected" : "other"}
              </div>
            )}
          >
            <Display />
          </Errors.SuspenseBoundary>
        </NullWrapper>,
        { onCaughtError: quiet },
      );
    });
    expect(utils.queryByTestId("error")?.textContent).toEqual("disconnected");
  });

  it("re-renders when a push changes the selected slice", () => {
    const harness = createHarness({ name: "before", value: 1 });
    const useName = harness.createSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current).toEqual("before");
    act(() => harness.set({ name: "after", value: 1 }));
    expect(result.current).toEqual("after");
  });

  it("keeps the previous identity when the selected slice is equal", () => {
    const harness = createHarness({ name: "same", value: 1 });
    const useNames = harness.createSelector((data) => [data.name], array.equal);
    const { result } = renderHook(() => useNames({ key: "a" }), { wrapper: Wrapper });
    const first = result.current;
    act(() => harness.set({ name: "same", value: 2 }));
    expect(result.current).toBe(first);
  });

  it("holds the last live value across an invalidation push", () => {
    const harness = createHarness({ name: "live", value: 1 });
    const useName = harness.createSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current).toEqual("live");
    act(() => harness.set(undefined));
    expect(result.current).toEqual("live");
  });

  it("throws the Core's NotFoundError when a push says nothing matches", async () => {
    const harness = createHarness({ name: "live", value: 1 });
    const useName = harness.createSelector((data) => data.name);
    const Display = (): ReactElement => <div>{useName({ key: "a" })}</div>;
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(
        <Wrapper>
          <Errors.SuspenseBoundary
            loading={null}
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
    expect(utils.getByText("live")).toBeTruthy();
    act(() => harness.set(undefined, new NotFoundError("resource not found")));
    expect(utils.queryByTestId("error")?.textContent).toEqual("resource not found");
  });

  it("memoizes the selection on the raw answer's reference", () => {
    const raw: Data = { name: "stable", value: 1 };
    const harness = createHarness(raw);
    const select = vi.fn((data: Data) => data.name);
    const useName = harness.createSelector(select);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current).toEqual("stable");
    const calls = select.mock.calls.length;
    act(() => harness.set(raw));
    expect(select.mock.calls.length).toEqual(calls);
  });

  it("re-selects when the query changes", () => {
    const byKey: Record<string, Data> = {
      a: { name: "alpha", value: 1 },
      b: { name: "beta", value: 2 },
    };
    let handler: query.ChangeHandler<Data> | undefined;
    const { createSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => byKey.a,
      onChange: (_, h) => {
        handler = h;
        return () => {};
      },
      getCached: ({ query: { key } }) => byKey[key],
    });
    const useName = createSelector((data) => data.name);
    const { result, rerender } = renderHook(({ key }) => useName({ key }), {
      wrapper: Wrapper,
      initialProps: { key: "a" },
    });
    expect(result.current).toEqual("alpha");
    rerender({ key: "b" });
    expect(result.current).toEqual("beta");
    expect(handler).toBeDefined();
  });

  it("passes selector-only query fields through to the projection", () => {
    const harness = createHarness({ name: "alpha,beta", value: 1 });
    const usePart = harness.createSelector<string, { key: string; index: number }>(
      (data, { index }) => data.name.split(",")[index],
    );
    const { result, rerender } = renderHook(
      ({ index }) => usePart({ key: "a", index }),
      {
        wrapper: Wrapper,
        initialProps: { index: 0 },
      },
    );
    expect(result.current).toEqual("alpha");
    rerender({ index: 1 });
    expect(result.current).toEqual("beta");
  });

  it("passes the connected client to the projection", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createSelector((data, _, c) =>
      c === client ? data.name : "other client",
    );
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current).toEqual("cached");
  });

  it("projects again for a new client on the same answer", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useOwner = harness.createSelector((_, __, c) =>
      c === client ? "first" : "second",
    );
    let current = client;
    const { result, rerender } = renderHook(() => useOwner({ key: "a" }), {
      wrapper: ({ children }) => (
        <Wrapper>
          <Synnax.TestProvider client={current}>{children}</Synnax.TestProvider>
        </Wrapper>
      ),
    });
    expect(result.current).toEqual("first");
    current = createTestClient();
    rerender();
    expect(result.current).toEqual("second");
  });

  it("refuses to mint when the definition has no cache read", () => {
    const { createSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => ({ name: "fetched", value: 0 }),
    });
    expect(() => createSelector((data) => data.name)).toThrow(UnexpectedError);
  });
});

describe("createResultSelector", () => {
  interface Data {
    name: string;
    value: number;
  }

  interface Harness {
    retrieve: ReturnType<typeof vi.fn<() => Promise<Data>>>;
    set: (next: query.Cached<Data> | undefined) => void;
    createResultSelector: Flux.CreateResultSelector<{ key: string }, Data>;
  }

  const createHarness = (
    initial?: query.Cached<Data>,
    retrieveImpl?: () => Promise<Data>,
  ): Harness => {
    let cached = initial;
    const handlers = new Set<query.ChangeHandler<Data>>();
    const retrieve = vi.fn(
      retrieveImpl ?? (async (): Promise<Data> => ({ name: "fetched", value: 0 })),
    );
    const { createResultSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
      onChange: (_, h) => {
        handlers.add(h);
        return () => handlers.delete(h);
      },
      getCached: () => cached,
    });
    return {
      retrieve,
      createResultSelector,
      set: (next) => {
        cached = next;
        handlers.forEach((h) => h(next));
      },
    };
  };

  it("selects an answer its fetch put in the cache with no change event", async () => {
    let cached: Data | undefined;
    const { createResultSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => {
        cached = { name: "fetched", value: 2 };
        return cached;
      },
      onChange: () => () => {},
      getCached: () => cached,
    });
    const useName = createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    await waitFor(() => expect(result.current.variant).toEqual("success"));
    expect(result.current.data).toEqual("fetched");
  });

  // Regression: mirrors the useResult contract — a settled failure must not
  // answer later mounts.
  it("retries a settled failure when a new mount reads the query", async () => {
    let fail = true;
    const harness = createHarness(undefined, async () => {
      if (fail) throw new Error("boom");
      return { name: "recovered", value: 4 };
    });
    const useName = harness.createResultSelector((data) => data.name);
    const first = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    await act(async () => {
      await Promise.resolve();
    });
    first.rerender();
    expect(first.result.current.variant).toEqual("error");
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
    first.unmount();
    fail = false;
    const second = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    await act(async () => {
      await Promise.resolve();
    });
    expect(harness.retrieve).toHaveBeenCalledTimes(2);
    expect(second.result.current.variant).toEqual("success");
    expect(second.result.current.data).toEqual("recovered");
  });

  it("refetches an invalidated slice that a push served after a failed fetch", async () => {
    let fail = true;
    const harness = createHarness(undefined, async () => {
      if (fail) throw new Error("boom");
      return { name: "fetched", value: 6 };
    });
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    await waitFor(() => expect(result.current.variant).toEqual("error"));
    fail = false;
    act(() => harness.set({ name: "pushed", value: 1 }));
    expect(result.current.data).toEqual("pushed");
    act(() => harness.set(undefined));
    expect(result.current.variant).not.toEqual("error");
    await waitFor(() => expect(result.current.data).toEqual("fetched"));
    expect(harness.retrieve).toHaveBeenCalledTimes(2);
  });

  it("serves the selected slice from the cache without fetching", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("success");
    expect(result.current.data).toEqual("cached");
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("fetches on a cold miss and settles to the selected slice", async () => {
    const harness = createHarness();
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("loading");
    await waitFor(() => expect(result.current.variant).toEqual("success"));
    expect(result.current.data).toEqual("fetched");
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
  });

  it("re-renders when a push changes the selected slice", () => {
    const harness = createHarness({ name: "before", value: 1 });
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.data).toEqual("before");
    act(() => harness.set({ name: "after", value: 1 }));
    expect(result.current.data).toEqual("after");
  });

  it("does not re-render when a push changes only unselected fields", () => {
    const harness = createHarness({ name: "same", value: 1 });
    const useName = harness.createResultSelector((data) => data.name);
    const renders = vi.fn();
    const { result } = renderHook(
      () => {
        renders();
        return useName({ key: "a" });
      },
      { wrapper: Wrapper },
    );
    const first = result.current;
    const before = renders.mock.calls.length;
    act(() => harness.set({ name: "same", value: 2 }));
    expect(renders.mock.calls.length).toEqual(before);
    expect(result.current).toBe(first);
  });

  it("passes the connected client to the projection", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createResultSelector((data, _, c) =>
      c === client ? data.name : "other client",
    );
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.data).toEqual("cached");
  });

  it("compares slices with the provided equality", () => {
    const harness = createHarness({ name: "a,b", value: 1 });
    const useParts = harness.createResultSelector(
      (data) => data.name.split(","),
      array.equal,
    );
    const { result } = renderHook(() => useParts({ key: "a" }), { wrapper: Wrapper });
    const first = result.current;
    act(() => harness.set({ name: "a,b", value: 2 }));
    expect(result.current).toBe(first);
  });

  it("reports a deleted answer as an error result", () => {
    const harness = createHarness(
      new query.Deleted<Data>({ name: "corpse", value: 1 }, TimeStamp.now()),
    );
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("error");
    assert(result.current.variant === "error");
    expect(Flux.DeletedError.matches(result.current.status.details.error)).toBe(true);
  });

  it("reads as disabled with a null query", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const useName = harness.createResultSelector((data) => data.name);
    const { result } = renderHook(() => useName(null), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("disabled");
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("refuses to mint when the definition has no cache read", () => {
    const { createResultSelector } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => ({ name: "fetched", value: 0 }),
    });
    expect(() => createResultSelector((data) => data.name)).toThrow(UnexpectedError);
  });
});

describe("useResult", () => {
  interface Data {
    name: string;
    value: number;
  }

  interface Harness {
    retrieve: ReturnType<typeof vi.fn<() => Promise<Data>>>;
    set: (next: query.Cached<Data> | undefined) => void;
    useResult: Flux.UseResult<{ key: string }, Data>;
  }

  const createHarness = (
    initial?: query.Cached<Data>,
    retrieveImpl?: () => Promise<Data>,
    awaitCreation?: boolean,
  ): Harness => {
    let cached = initial;
    const handlers = new Set<query.ChangeHandler<Data>>();
    const retrieve = vi.fn(
      retrieveImpl ?? (async (): Promise<Data> => ({ name: "fetched", value: 0 })),
    );
    const { useResult } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
      onChange: (_, h) => {
        handlers.add(h);
        return () => handlers.delete(h);
      },
      getCached: () => cached,
      awaitCreation,
    });
    return {
      retrieve,
      useResult,
      set: (next) => {
        cached = next;
        handlers.forEach((h) => h(next));
      },
    };
  };

  it("reads an answer its fetch put in the cache with no change event", async () => {
    let cached: Data | undefined;
    const { useResult } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => {
        cached = { name: "fetched", value: 2 };
        return cached;
      },
      onChange: () => () => {},
      getCached: () => cached,
    });
    const { result } = renderHook(() => useResult({ key: "a" }), { wrapper: Wrapper });
    await waitFor(() => expect(result.current.variant).toEqual("success"));
    expect(result.current.data).toEqual({ name: "fetched", value: 2 });
  });

  it("does not re-read other queries when a fetch answers", async () => {
    const answers = new Map<string, Data>([["a", { name: "a", value: 1 }]]);
    const fetched = Promise.withResolvers<Data>();
    const getCached = vi.fn(({ query }: { query: { key: string } }) =>
      answers.get(query.key),
    );
    const { useResult } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve: async () => await fetched.promise,
      onChange: () => () => {},
      getCached,
    });
    renderHook(() => useResult({ key: "a" }), { wrapper: Wrapper });
    const b = renderHook(() => useResult({ key: "b" }), { wrapper: Wrapper });
    const readsOfA = (): number =>
      getCached.mock.calls.filter(([{ query }]) => query.key === "a").length;
    const before = readsOfA();
    await act(async () => {
      answers.set("b", { name: "b", value: 2 });
      fetched.resolve({ name: "b", value: 2 });
      await fetched.promise;
    });
    await waitFor(() => expect(b.result.current.variant).toEqual("success"));
    expect(readsOfA()).toEqual(before);
  });

  it("serves the cached answer without fetching", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    expect(result.current.variant).toEqual("success");
    expect(result.current.data).toEqual({ name: "cached", value: 1 });
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("serves an all-cached keys query on the first render without a fetch", async () => {
    const [first, second] = await client.labels.create([
      { name: `keys-a-${id.create()}`, color: { type: "fixed", value: "#000000" } },
      { name: `keys-b-${id.create()}`, color: { type: "fixed", value: "#000000" } },
    ]);
    await client.labels.retrieve(first.key);
    await client.labels.retrieve(second.key);
    const retrieve = vi.fn(
      async ({ client, query }: Flux.RetrieveParams<{ keys: label.Key[] }>) =>
        await client.labels.retrieve(query.keys),
    );
    const { useResult } = Flux.createRetrieve<{ keys: label.Key[] }, label.Label[]>({
      name: "Labels",
      retrieve,
      onChange: ({ client, query }, handler) =>
        client.labels.watch(query.keys).onChange(handler),
      getCached: ({ client, query }) => client.labels.watch(query.keys).getCached(),
    });
    const { result } = renderHook(() => useResult({ keys: [first.key, second.key] }), {
      wrapper: Wrapper,
    });
    expect(result.current.variant).toEqual("success");
    expect(result.current.data?.map(({ name }) => name)).toEqual([
      first.name,
      second.name,
    ]);
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("re-renders a composed keys answer when a member changes", async () => {
    const [first, second] = await client.labels.create([
      { name: `live-a-${id.create()}`, color: { type: "fixed", value: "#000000" } },
      { name: `live-b-${id.create()}`, color: { type: "fixed", value: "#000000" } },
    ]);
    await client.labels.retrieve(first.key);
    await client.labels.retrieve(second.key);
    const { useResult } = Flux.createRetrieve<{ keys: label.Key[] }, label.Label[]>({
      name: "Labels",
      retrieve: async ({ client, query }) => await client.labels.retrieve(query.keys),
      onChange: ({ client, query }, handler) =>
        client.labels.watch(query.keys).onChange(handler),
      getCached: ({ client, query }) => client.labels.watch(query.keys).getCached(),
    });
    const { result } = renderHook(() => useResult({ keys: [first.key, second.key] }), {
      wrapper: Wrapper,
    });
    expect(result.current.variant).toEqual("success");
    const renamed = `live-a-renamed-${id.create()}`;
    await client.labels.dispatch(
      first.key,
      label.set({ path: ["name"], value: renamed }),
    );
    await waitFor(
      () =>
        expect(result.current.data?.map(({ name }) => name)).toEqual([
          renamed,
          second.name,
        ]),
      { timeout: 5000 },
    );
  });

  it("reports loading on a cold miss and serves the fetch once it lands", async () => {
    let resolveRetrieve: (value: Data) => void = () => {};
    const harness = createHarness(
      undefined,
      () =>
        new Promise<Data>((resolve) => {
          resolveRetrieve = resolve;
        }),
    );
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    expect(result.current.variant).toEqual("loading");
    expect(result.current.data).toBeUndefined();
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
    await act(async () => {
      const data = { name: "fetched", value: 2 };
      resolveRetrieve(data);
      harness.set(data);
    });
    expect(result.current.variant).toEqual("success");
    expect(result.current.data).toEqual({ name: "fetched", value: 2 });
  });

  it("dedupes concurrent cold reads into one fetch", () => {
    const harness = createHarness(undefined, () => new Promise<Data>(() => {}));
    renderHook(
      () => [harness.useResult({ key: "a" }), harness.useResult({ key: "a" })],
      { wrapper: Wrapper },
    );
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
  });

  // Regression: a render React discards must not fetch, so the cold path starts
  // its fetch after commit rather than from the render body.
  it("starts the cold fetch after the render that requests it", () => {
    const harness = createHarness(undefined, () => new Promise<Data>(() => {}));
    const duringRender: number[] = [];
    renderHook(
      () => {
        const result = harness.useResult({ key: "a" });
        duringRender.push(harness.retrieve.mock.calls.length);
        return result;
      },
      { wrapper: Wrapper },
    );
    expect(duringRender[0]).toEqual(0);
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
  });

  it("surfaces a failed fetch as an error without refetching or logging", async () => {
    const harness = createHarness(undefined, async () => {
      throw new Error("boom");
    });
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const { result, rerender } = renderHook(() => harness.useResult({ key: "a" }), {
        wrapper: Wrapper,
      });
      await act(async () => {
        await Promise.resolve();
      });
      rerender();
      expect(result.current.variant).toEqual("error");
      expect(result.current.data).toBeUndefined();
      expect(result.current.status.description).toContain("boom");
      expect(harness.retrieve).toHaveBeenCalledTimes(1);
      expect(consoleError).not.toHaveBeenCalled();
    } finally {
      consoleError.mockRestore();
    }
  });

  // Regression: a settled failure must not answer later mounts. Permission
  // checks read false forever after one startup blip when it does.
  it("retries a settled failure when a new mount reads the query", async () => {
    let fail = true;
    const harness = createHarness(undefined, async () => {
      if (fail) throw new Error("boom");
      return { name: "recovered", value: 4 };
    });
    const first = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await act(async () => {
      await Promise.resolve();
    });
    first.rerender();
    expect(first.result.current.variant).toEqual("error");
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
    first.unmount();
    fail = false;
    const second = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(harness.retrieve).toHaveBeenCalledTimes(2);
    expect(second.result.current.variant).toEqual("success");
    expect(second.result.current.data).toEqual({ name: "recovered", value: 4 });
  });

  it("serves a record created after a not-found fetch without logging", async () => {
    const harness = createHarness(
      undefined,
      async () => {
        throw new NotFoundError("nope");
      },
      true,
    );
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const { result } = renderHook(() => harness.useResult({ key: "a" }), {
        wrapper: Wrapper,
      });
      await act(async () => {
        await Promise.resolve();
      });
      expect(result.current.variant).toEqual("loading");
      await act(async () => {
        harness.set({ name: "created", value: 3 });
      });
      expect(result.current.variant).toEqual("success");
      expect(result.current.data).toEqual({ name: "created", value: 3 });
      expect(consoleError).not.toHaveBeenCalled();
    } finally {
      consoleError.mockRestore();
    }
  });

  it("reports a deleted record as an error without fetching", () => {
    const harness = createHarness(
      new query.Deleted<Data>({ name: "corpse", value: 1 }, TimeStamp.now()),
    );
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    assert(result.current.variant === "error");
    expect(result.current.data).toBeUndefined();
    expect(Flux.DeletedError.matches(result.current.status.details.error)).toBe(true);
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("reports disabled when no client is connected", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const NullWrapper = createSynnaxWrapper({ client: null });
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: NullWrapper,
    });
    expect(result.current.variant).toEqual("disabled");
    expect(result.current.data).toBeUndefined();
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("re-renders when the cached answer changes", async () => {
    const harness = createHarness({ name: "one", value: 1 });
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await act(async () => {
      harness.set({ name: "two", value: 2 });
    });
    expect(result.current.variant).toEqual("success");
    expect(result.current.data).toEqual({ name: "two", value: 2 });
  });

  it("skips the read entirely for a null query", () => {
    const harness = createHarness({ name: "cached", value: 1 });
    const { result } = renderHook(() => harness.useResult(null), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("disabled");
    expect(result.current.data).toBeUndefined();
    expect(harness.retrieve).not.toHaveBeenCalled();
  });

  it("serves a settled answer once for a definition without getCached", async () => {
    const retrieve = vi.fn(async (): Promise<Data> => ({ name: "one-shot", value: 4 }));
    const { useResult } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
    });
    const { result } = renderHook(() => useResult({ key: "a" }), { wrapper: Wrapper });
    expect(result.current.variant).toEqual("loading");
    await waitFor(() =>
      expect(result.current.data).toEqual({ name: "one-shot", value: 4 }),
    );
    expect(result.current.variant).toEqual("success");
    expect(retrieve).toHaveBeenCalledTimes(1);
  });

  it("fetches on each mount of a definition without getCached", async () => {
    let value = 1;
    const retrieve = vi.fn(async (): Promise<Data> => ({ name: "one", value }));
    const { useResult } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
    });
    const mount = () => renderHook(() => useResult({ key: "a" }), { wrapper: Wrapper });
    const first = mount();
    await waitFor(() => expect(first.result.current.data?.value).toEqual(1));
    first.unmount();
    value = 2;
    const second = mount();
    expect(second.result.current.data?.value).toEqual(1);
    await waitFor(() => expect(second.result.current.data?.value).toEqual(2));
    expect(retrieve).toHaveBeenCalledTimes(2);
  });

  it("serves a settled answer when the retrieve never reaches the cache", async () => {
    const harness = createHarness(undefined, async () => ({
      name: "off-cache",
      value: 5,
    }));
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    expect(result.current.variant).toEqual("loading");
    await waitFor(() =>
      expect(result.current.data).toEqual({ name: "off-cache", value: 5 }),
    );
    expect(harness.retrieve).toHaveBeenCalledTimes(1);
  });

  it("refetches an invalidated answer that a push served after a failed fetch", async () => {
    let fail = true;
    const harness = createHarness(undefined, async () => {
      if (fail) throw new Error("boom");
      return { name: "fetched", value: 6 };
    });
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await waitFor(() => expect(result.current.variant).toEqual("error"));
    fail = false;
    act(() => harness.set({ name: "pushed", value: 1 }));
    expect(result.current.data).toEqual({ name: "pushed", value: 1 });
    act(() => harness.set(undefined));
    expect(result.current.variant).not.toEqual("error");
    await waitFor(() =>
      expect(result.current.data).toEqual({ name: "fetched", value: 6 }),
    );
    expect(harness.retrieve).toHaveBeenCalledTimes(2);
  });

  it("refetches an invalidated answer that a push served while a fetch failed", async () => {
    let fail = true;
    let reject: (error: Error) => void = () => {};
    const harness = createHarness(undefined, async () => {
      if (!fail) return { name: "fetched", value: 6 };
      return await new Promise<Data>((_, rej) => {
        reject = rej;
      });
    });
    const { result } = renderHook(() => harness.useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await waitFor(() => expect(harness.retrieve).toHaveBeenCalledTimes(1));
    act(() => harness.set({ name: "pushed", value: 1 }));
    fail = false;
    await act(async () => reject(new Error("boom")));
    expect(result.current.data).toEqual({ name: "pushed", value: 1 });
    act(() => harness.set(undefined));
    expect(result.current.variant).not.toEqual("error");
    await waitFor(() =>
      expect(result.current.data).toEqual({ name: "fetched", value: 6 }),
    );
    expect(harness.retrieve).toHaveBeenCalledTimes(2);
  });

  it("refetches an invalidated answer that a refresh put in the cache", async () => {
    let fail = true;
    let cached: Data | undefined;
    const handlers = new Set<query.ChangeHandler<Data>>();
    const retrieve = vi.fn(async (): Promise<Data> => {
      if (fail) throw new Error("boom");
      cached = { name: "fetched", value: 7 };
      return cached;
    });
    const { useResult, useRefresh } = Flux.createRetrieve<{ key: string }, Data>({
      name: "Resource",
      retrieve,
      onChange: (_, h) => {
        handlers.add(h);
        return () => handlers.delete(h);
      },
      getCached: () => cached,
    });
    const { result } = renderHook(
      () => ({ read: useResult({ key: "a" }), refresh: useRefresh() }),
      { wrapper: Wrapper },
    );
    await waitFor(() => expect(result.current.read.variant).toEqual("error"));
    fail = false;
    act(() => result.current.refresh({ key: "a" }));
    await waitFor(() => expect(result.current.read.variant).toEqual("success"));
    act(() => {
      cached = undefined;
      handlers.forEach((h) => h(undefined));
    });
    expect(result.current.read.variant).not.toEqual("error");
    await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(3));
    await waitFor(() => expect(result.current.read.variant).toEqual("success"));
  });

  describe("identity stability", () => {
    it("returns the identical result across re-renders while the answer holds", () => {
      const harness = createHarness({ name: "cached", value: 1 });
      const { result, rerender } = renderHook(() => harness.useResult({ key: "a" }), {
        wrapper: Wrapper,
      });
      const first = result.current;
      rerender();
      expect(result.current).toBe(first);
    });

    it("returns a new result when the answer changes", async () => {
      const harness = createHarness({ name: "one", value: 1 });
      const { result } = renderHook(() => harness.useResult({ key: "a" }), {
        wrapper: Wrapper,
      });
      const first = result.current;
      await act(async () => {
        harness.set({ name: "two", value: 2 });
      });
      expect(result.current).not.toBe(first);
      expect(result.current.data).toEqual({ name: "two", value: 2 });
    });

    it("returns the identical loading result across re-renders", () => {
      const harness = createHarness(undefined, () => new Promise<Data>(() => {}));
      const { result, rerender } = renderHook(() => harness.useResult({ key: "a" }), {
        wrapper: Wrapper,
      });
      const first = result.current;
      expect(first.variant).toEqual("loading");
      rerender();
      expect(result.current).toBe(first);
    });

    it("returns the identical disabled result across re-renders", () => {
      const harness = createHarness({ name: "cached", value: 1 });
      const { result, rerender } = renderHook(() => harness.useResult(null), {
        wrapper: Wrapper,
      });
      const first = result.current;
      expect(first.variant).toEqual("disabled");
      rerender();
      expect(result.current).toBe(first);
    });
  });
});

describe("normalizeQuery", () => {
  type Query = { key: string; includeStatus?: boolean };

  it("hands every callback the one normalized, identity-stable query", async () => {
    const seen: Query[] = [];
    const { useResult } = Flux.createRetrieve<Query, number>({
      name: "Resource",
      normalizeQuery: (query) => ({ includeStatus: true, ...query }),
      retrieve: async ({ query }) => {
        seen.push(query);
        return 1;
      },
      onChange: ({ query }) => {
        seen.push(query);
        return () => {};
      },
      getCached: ({ query }) => {
        seen.push(query);
        return undefined;
      },
    });
    const { rerender } = renderHook(() => useResult({ key: "a" }), {
      wrapper: Wrapper,
    });
    await act(async () => {
      await Promise.resolve();
    });
    rerender();
    rerender();
    expect(seen.length).toBeGreaterThan(2);
    const identities = new Set(seen);
    expect(identities.size).toBe(1);
    expect(seen[0]).toEqual({ key: "a", includeStatus: true });
  });

  it("keeps the caller's value over the merged default", () => {
    const seen: Query[] = [];
    const { useResult } = Flux.createRetrieve<Query, number>({
      name: "Resource",
      normalizeQuery: (query) => ({ includeStatus: true, ...query }),
      retrieve: async () => 1,
      getCached: ({ query }) => {
        seen.push(query);
        return 1;
      },
    });
    renderHook(() => useResult({ key: "a", includeStatus: false }), {
      wrapper: Wrapper,
    });
    expect(seen[0]).toEqual({ key: "a", includeStatus: false });
  });
});
