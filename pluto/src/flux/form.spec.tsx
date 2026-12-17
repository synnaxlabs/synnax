// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label, PathError, query, ValidationError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import type { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { color, deep, sleep, TimeSpan } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import { type ReactElement, useLayoutEffect } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { Synnax } from "@/synnax";
import { createSynnaxWrapper, renderHookSuspended } from "@/testutil";

const formSchema = z.object({
  key: z.string(),
  name: z.string().min(1, "Name is required"),
  age: z.number().positive("Age must be positive"),
});

const path = deep.path<z.infer<typeof formSchema>>();
const noted = deep.path<{ note?: string | null }>();

type Params = {
  key?: string;
};

const client = createTestClient();
const Wrapper = createSynnaxWrapper({ client });

// The client brings its change stream up in the background, and a fetch that fails
// across the epoch advance that lands with it fetches again. Let the advance land
// before the first test rather than under one.
beforeAll(async () => {
  await waitFor(() => expect(client.connection.status.details.epoch).toBe(1));
});

const DEBOUNCE = TimeSpan.milliseconds(100);
// Long enough that a debounced save would have landed by now.
const SETTLE = TimeSpan.milliseconds(500);

describe("useForm", () => {
  let controller: AbortController;
  beforeEach(() => {
    controller = new AbortController();
  });
  afterEach(() => {
    controller.abort();
  });
  describe("no existing entity", () => {
    it("should return the initial values as the form values", async () => {
      const retrieve = vi.fn().mockReturnValue(null);
      const update = vi.fn();
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "John Doe",
              age: 25,
            },
            schema: formSchema,
            name: "test",
            retrieve,
            update,
          })({ query: null }),
        { wrapper: Wrapper },
      );
      expect(result.current.form.value()).toEqual({
        key: "",
        name: "John Doe",
        age: 25,
      });
      await waitFor(() => {
        expect(retrieve).not.toHaveBeenCalled();
        expect(update).not.toHaveBeenCalled();
      });
    });
  });

  describe("existing entity", () => {
    it("should return the existing entity as the form values", async () => {
      const retrieve = vi.fn(async () => ({
        key: "123",
        name: "Apple Cat",
        age: 30,
      }));
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: {
          key: "",
          name: "",
          age: 0,
        },
        schema: formSchema,
        name: "test",
        retrieve,
        update: vi.fn(),
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        { wrapper: Wrapper },
      );
      expect(retrieve).toHaveBeenCalledTimes(1);
      expect(result.current.form.value()).toEqual({
        key: "123",
        name: "Apple Cat",
        age: 30,
      });
    });

    it("should read the record again when a form with no cache mounts again", async () => {
      let stored = { key: "123", name: "Before", age: 30 };
      const retrieve = vi.fn(async () => stored);
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        update: vi.fn(),
      });
      const first = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        {
          wrapper: Wrapper,
        },
      );
      first.unmount();
      stored = { ...stored, name: "After" };
      const second = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        { wrapper: Wrapper },
      );
      expect(second.result.current.form.value().name).toBe("After");
      expect(retrieve).toHaveBeenCalledTimes(2);
    });

    it("should keep the record for a form still mounted when another unmounts", async () => {
      let stored = { key: "123", name: "Before", age: 30 };
      const retrieve = vi.fn(async () => stored);
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        update: vi.fn(),
      });
      const first = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        { wrapper: Wrapper },
      );
      const second = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        { wrapper: Wrapper },
      );
      second.unmount();
      stored = { ...stored, name: "After" };
      await act(async () => first.rerender());
      expect(first.result.current.form.value().name).toBe("Before");
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("should route a failed read to the error boundary", async () => {
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => {
          throw new Error("boom");
        },
        update: vi.fn(),
      });
      const Display = (): ReactElement => {
        useForm({ query: { key: "gone" } });
        return <div data-testid="loaded" />;
      };
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={<div>loading</div>}
              FallbackComponent={({ error }) => (
                <div data-testid="error">{error.message}</div>
              )}
            >
              <Display />
            </Errors.SuspenseBoundary>
          </Wrapper>,
          { onCaughtError: () => {} },
        );
      });
      await act(async () => {
        await Promise.resolve();
      });
      expect(utils.queryByTestId("error")?.textContent).toBe("Failed to retrieve test");
    });

    it("should fill the form from a change that lands after the fetch fails, before the replay", async () => {
      const cats = new Map([["1", { key: "1", name: "Apple Cat", age: 3 }]]);
      let fail: (error: Error) => void = () => {};
      const retrieve = vi.fn(
        async () =>
          await new Promise<z.infer<typeof formSchema>>((_, reject) => {
            fail = reject;
          }),
      );
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        getCached: ({ query: { key } }) => cats.get(key as string),
        update: vi.fn(),
      });
      let form: Form.UseReturn<typeof formSchema> | undefined;
      const Display = ({ k }: { k: string }): ReactElement => {
        form = useForm({ query: { key: k } }).form;
        return <div data-testid="loaded" />;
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
        utils = render(tree("1"), { onCaughtError: () => {} });
      });
      expect(form?.value().name).toBe("Apple Cat");
      await act(async () => {
        utils.rerender(tree("2"));
      });
      await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(1));
      await act(async () => {
        fail(new Error("boom"));
        await sleep.sleep(TimeSpan.ZERO);
        cats.set("2", { key: "2", name: "Late Cat", age: 4 });
      });
      await waitFor(() => expect(form?.value().name).toBe("Late Cat"));
      expect(utils.queryByTestId("error")).toBeNull();
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("should serve a cached answer without fetching", () => {
      const retrieve = vi.fn();
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        getCached: () => ({ key: "123", name: "Cached Cat", age: 30 }),
        update: vi.fn(),
      });
      const { result } = renderHook(() => useForm({ query: { key: "123" } }), {
        wrapper: Wrapper,
      });
      expect(retrieve).not.toHaveBeenCalled();
      expect(result.current.form.value()).toEqual({
        key: "123",
        name: "Cached Cat",
        age: 30,
      });
    });

    it("should read the cache once per query rather than once per render", () => {
      const getCached = vi.fn(() => ({ key: "123", name: "Cached Cat", age: 30 }));
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: vi.fn(),
        getCached,
        update: vi.fn(),
      });
      const { rerender } = renderHook(() => useForm({ query: { key: "123" } }), {
        wrapper: Wrapper,
      });
      const onMount = getCached.mock.calls.length;
      rerender();
      rerender();
      expect(getCached).toHaveBeenCalledTimes(onMount);
    });

    it("should not refetch when the fetch lands the answer in the cache", async () => {
      const cat = { key: "123", name: "Apple Cat", age: 30 };
      let cached: typeof cat | undefined;
      const retrieve = vi.fn(async () => {
        cached = cat;
        return cat;
      });
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        getCached: () => cached,
        update: vi.fn(),
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "123" } }),
        { wrapper: Wrapper },
      );
      expect(result.current.form.value()).toEqual(cat);
      expect(retrieve).toHaveBeenCalledTimes(1);
    });

    it("should replace the form values when the query points at another record", async () => {
      const cats: Record<string, z.infer<typeof formSchema>> = {
        "1": { key: "1", name: "Apple Cat", age: 30 },
        "2": { key: "2", name: "Banana Cat", age: 12 },
      };
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async ({ query: { key } }) => cats[key as string],
        update: vi.fn(),
      });
      const { result, rerender } = await renderHookSuspended(
        ({ key }: { key: string }) => useForm({ query: { key } }),
        { wrapper: Wrapper, initialProps: { key: "1" } },
      );
      expect(result.current.form.value().name).toEqual("Apple Cat");
      await act(async () => {
        rerender({ key: "2" });
      });
      expect(result.current.form.value()).toEqual(cats["2"]);
    });

    it("should ask the new client for its answer when the client changes under the same query", async () => {
      const next = createTestClient();
      const retrieve = vi.fn(async () => ({ key: "1", name: "Banana Cat", age: 4 }));
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve,
        getCached: ({ client: c }) =>
          c === client ? { key: "1", name: "Apple Cat", age: 3 } : undefined,
        update: vi.fn(),
      });
      const Display = (): ReactElement => {
        useForm({ query: { key: "1" } });
        return <div data-testid="loaded" />;
      };
      const tree = (c: typeof client): ReactElement => (
        <Wrapper>
          <Synnax.TestProvider client={c}>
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
        utils = render(tree(client));
      });
      expect(retrieve).not.toHaveBeenCalled();
      await act(async () => {
        utils.rerender(tree(next));
      });
      await waitFor(() =>
        expect(retrieve).toHaveBeenCalledWith(
          expect.objectContaining({ client: next, query: { key: "1" } }),
        ),
      );
      await waitFor(() => expect(utils.queryByTestId("loaded")).not.toBeNull());
      expect(utils.queryByTestId("error")).toBeNull();
    });
  });

  describe("getCached", () => {
    const CACHED = { key: "123", name: "Apple Cat", age: 30 };
    const FETCHED = { key: "123", name: "Fetched", age: 40 };
    const INITIAL = { key: "", name: "", age: 0 };

    // The definition is minted once, as production does: a per-render one would
    // hand every render a fresh fetch-dedup cache.
    const renderForm = async (
      getCached: (params: { query: Params }) => typeof CACHED | undefined,
      params: Partial<Flux.UseFormParams<Params, typeof formSchema>> = {},
    ) => {
      const retrieve = vi.fn(async () => FETCHED);
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: INITIAL,
        schema: formSchema,
        name: "test",
        getCached,
        retrieve,
        update: vi.fn(),
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "123" }, ...params }),
        { wrapper: Wrapper },
      );
      return { result, retrieve };
    };

    it("should fill the form from the cache without fetching", async () => {
      const { result, retrieve } = await renderForm(() => CACHED);
      expect(result.current.form.value()).toEqual(CACHED);
      expect(retrieve).not.toHaveBeenCalled();
    });

    it("should fetch when the cache misses", async () => {
      const { result, retrieve } = await renderForm(() => undefined);
      expect(retrieve).toHaveBeenCalledTimes(1);
      expect(result.current.form.value()).toEqual(FETCHED);
    });

    it("should prefer the record it read over explicit initial values", async () => {
      const { result, retrieve } = await renderForm(() => CACHED, {
        initialValues: { key: "456", name: "Explicit", age: 50 },
      });
      expect(result.current.form.value()).toEqual(CACHED);
      expect(retrieve).not.toHaveBeenCalled();
    });
  });

  it("should validate form values as they are set", async () => {
    const update = vi.fn();
    const retrieve = vi.fn().mockReturnValue(null);
    const { result } = renderHook(
      () =>
        Flux.createForm<Params, typeof formSchema>({
          initialValues: {
            key: "",
            name: "John Doe",
            age: 25,
          },
          schema: formSchema,
          name: "test",
          retrieve,
          update,
        })({ query: null }),
      { wrapper: Wrapper },
    );

    act(() => {
      result.current.form.set(path.name, "");
    });

    const fieldStatus = result.current.form.get(path.name).status;
    expect(fieldStatus.variant).toEqual("error");
    expect(fieldStatus.message).toEqual("Name is required");
  });

  it("should validate form values before saving", async () => {
    const update = vi.fn();
    const retrieve = vi.fn().mockReturnValue(null);
    const { result } = renderHook(
      () =>
        Flux.createForm<Params, typeof formSchema>({
          initialValues: {
            key: "",
            name: "",
            age: 25,
          },
          schema: formSchema,
          name: "test",
          retrieve,
          update,
        })({ query: null }),
      { wrapper: Wrapper },
    );
    act(() => {
      result.current.save({ signal: controller.signal });
    });
    const status = result.current.form.get(path.name).status;
    expect(status.variant).toEqual("success");
    await waitFor(() => {
      expect(retrieve).not.toHaveBeenCalled();
      expect(update).not.toHaveBeenCalled();
      const fieldStatus = result.current.form.get(path.name).status;
      expect(fieldStatus.variant).toEqual("error");
      expect(fieldStatus.message).toEqual("Name is required");
    });
  });

  describe("a save that fails to validate", () => {
    // Holds the first save open, so a later save can queue behind it.
    const renderInvalid = (autoSave = false) => {
      const update = vi.fn();
      const { promise: entered, resolve: enter } = Promise.withResolvers<void>();
      const { promise: held, resolve: release } = Promise.withResolvers<void>();
      const { result } = renderHook(
        () => ({
          ...Flux.createForm<Params, typeof formSchema>({
            initialValues: { key: "", name: "John Doe", age: 25 },
            schema: formSchema,
            name: "test",
            update: async () => {
              update();
              enter();
              await held;
            },
          })({ query: null, autoSave, autoSaveDebounce: 0 }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper },
      );
      const focused = vi.fn();
      act(() => {
        result.current.form.addFocusHandler(path.name, focused);
      });
      return { result, update, focused, entered, release };
    };

    it("should ask the part that shows the first error to take focus", async () => {
      const { result, update, focused } = renderInvalid();
      act(() => result.current.form.set(path.name, ""));
      expect(await result.current.saveAsync()).toBe(false);
      expect(focused).toHaveBeenCalledWith("name");
      expect(update).not.toHaveBeenCalled();
      expect(result.current.notifications).toEqual([]);
    });

    it("should show the first error in a toast when no part takes focus", async () => {
      const { result } = renderInvalid();
      act(() => result.current.form.set(path.age, -1));
      expect(await result.current.saveAsync()).toBe(false);
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to create test", description: "Age must be positive" },
        ]),
      );
    });

    it("should not focus or toast when an autosave fails to validate", async () => {
      const { result, update, focused } = renderInvalid(true);
      act(() => result.current.form.set(path.name, ""));
      await expectAlways(() => {
        expect(focused).not.toHaveBeenCalled();
        expect(result.current.notifications).toEqual([]);
      });
      expect(update).not.toHaveBeenCalled();
    });

    it("should focus the first error when a save joins a queued autosave", async () => {
      const { result, focused, entered, release } = renderInvalid(true);
      const running = result.current.saveAsync();
      await entered;
      // With no debounce, the edit queues its autosave behind the running save.
      act(() => result.current.form.set(path.name, ""));
      const joined = result.current.saveAsync();
      await act(async () => release());
      expect(await running).toBe(true);
      expect(await joined).toBe(false);
      expect(focused).toHaveBeenCalledWith("name");
    });

    it("should keep a queued save explicit when an autosave joins it", async () => {
      const { result, focused, entered, release } = renderInvalid(true);
      const running = result.current.saveAsync();
      await entered;
      const queued = result.current.saveAsync();
      act(() => result.current.form.set(path.name, ""));
      await act(async () => release());
      expect(await running).toBe(true);
      expect(await queued).toBe(false);
      expect(focused).toHaveBeenCalledWith("name");
    });
  });

  describe("the status of a failed save", () => {
    const refused = async (): Promise<void> => {
      throw new Error("refused");
    };
    const failingForm = (
      params: Partial<Flux.CreateFormParams<Params, typeof formSchema>> = {},
    ) =>
      Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "John Doe", age: 25 },
        schema: formSchema,
        name: "test",
        update: refused,
        ...params,
      });

    it("should say create for a record that the form never stored", async () => {
      const useForm = failingForm();
      const { result } = renderHook(
        () => ({
          ...useForm({ query: null }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper },
      );
      expect(await result.current.saveAsync()).toBe(false);
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to create test", description: "refused" },
        ]),
      );
    });

    it("should say update for a stored record", async () => {
      const useForm = failingForm({
        retrieve: async () => ({ key: "123", name: "Apple Cat", age: 30 }),
      });
      const { result } = await renderHookSuspended(
        () => ({
          ...useForm({ query: { key: "123" } }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper },
      );
      expect(await result.current.saveAsync()).toBe(false);
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to update test" },
        ]),
      );
    });

    it("should name the record in the status", async () => {
      const useForm = failingForm({ statusName: ({ name }) => name });
      const { result } = renderHook(
        () => ({
          ...useForm({ query: null }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper },
      );
      expect(await result.current.saveAsync()).toBe(false);
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { name: "John Doe", message: "Failed to create test" },
        ]),
      );
    });

    it("should say create for a new record after a save that reset the form for another", async () => {
      let refuse = false;
      const useForm = failingForm({
        isNew: ({ key }) => key === "",
        update: async ({ set }) => {
          if (refuse) await refused();
          set(path.key, "123");
        },
      });
      // As "Create more" does.
      const afterSave: Flux.UseFormParams<Params, typeof formSchema>["afterSave"] = ({
        reset,
      }) => reset({ key: "", name: "Jane Doe", age: 25 });
      const { result } = renderHook(
        () => ({
          ...useForm({ query: null, afterSave }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper },
      );
      expect(await result.current.saveAsync()).toBe(true);
      refuse = true;
      expect(await result.current.saveAsync()).toBe(false);
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to create test" },
        ]),
      );
    });
  });

  describe("a save that the Core refuses at one value", () => {
    const refusedSchema = z.object({
      key: z.string(),
      config: z.object({ displayName: z.string() }),
    });
    const refused = deep.path<z.infer<typeof refusedSchema>>();

    interface RefusedOptions {
      autoSave?: boolean;
      /** Holds the refused update open until it settles. */
      held?: Promise<void>;
    }

    const renderRefused = async (
      error: Error,
      { autoSave = false, held }: RefusedOptions = {},
    ) => {
      const entered = Promise.withResolvers<void>();
      const useForm = Flux.createForm<Params, typeof refusedSchema>({
        initialValues: { key: "", config: { displayName: "" } },
        schema: refusedSchema,
        name: "test",
        // Every record has one display name, so only a re-point tells them apart.
        retrieve: async ({ query: { key } }) => ({
          key: key as string,
          config: { displayName: "Oven" },
        }),
        update: async () => {
          entered.resolve();
          await held;
          throw error;
        },
      });
      const { result, rerender } = await renderHookSuspended(
        ({ key }: { key: string }) => ({
          ...useForm({ query: { key }, autoSave, autoSaveDebounce: 0 }),
          notifications: Status.useNotifications().statuses,
        }),
        { wrapper: Wrapper, initialProps: { key: "1" } },
      );
      const focused = vi.fn();
      act(() => {
        result.current.form.addFocusHandler(refused.config.displayName, focused);
      });
      /** Starts an explicit save. act flushes the result that it sets. */
      const save = () => {
        let saving!: Promise<boolean>;
        act(() => {
          saving = result.current.saveAsync();
        });
        return {
          entered: async () => await act(async () => await entered.promise),
          settled: async () => {
            let saved!: boolean;
            await act(async () => {
              saved = await saving;
            });
            return saved;
          },
        };
      };
      return { result, rerender, focused, save };
    };

    const unique = () =>
      new PathError(["config", "display_name"], new ValidationError("must be unique"));

    const expectToast = async (
      result: { current: { notifications: unknown[] } },
      description: string,
    ) =>
      await waitFor(() =>
        expect(result.current.notifications).toMatchObject([
          { message: "Failed to update test", description },
        ]),
      );

    it("should put the error on the field of the value as a sentence and focus it", async () => {
      const { result, focused, save } = await renderRefused(unique());
      expect(await save().settled()).toBe(false);
      expect(result.current.form.get(refused.config.displayName).status).toMatchObject({
        variant: "error",
        message: "Display name must be unique",
      });
      expect(focused).toHaveBeenCalledWith("config.displayName");
      expect(result.current.variant).toBe("success");
      expect(result.current.notifications).toEqual([]);
    });

    it("should show the error in a toast when only a part above the value takes focus", async () => {
      const { result, save } = await renderRefused(
        new PathError(["config", "owner"], new ValidationError("must exist")),
      );
      const above = vi.fn();
      act(() => {
        result.current.form.addFocusHandler(refused.config, above);
      });
      expect(await save().settled()).toBe(false);
      expect(result.current.variant).toBe("error");
      await expectToast(result, "config.owner: must exist");
      expect(above).not.toHaveBeenCalled();
    });

    it("should show the error in a toast when the value changes during the save", async () => {
      const held = Promise.withResolvers<void>();
      const { result, focused, save } = await renderRefused(unique(), {
        held: held.promise,
      });
      const saving = save();
      await saving.entered();
      act(() => result.current.form.set(refused.config.displayName, "Kiln"));
      held.resolve();
      expect(await saving.settled()).toBe(false);
      await expectToast(result, "config.display_name: must be unique");
      expect(
        result.current.form.get(refused.config.displayName).status.variant,
      ).not.toBe("error");
      expect(focused).not.toHaveBeenCalled();
    });

    it("should show the error in a toast when the form re-points during the save", async () => {
      const held = Promise.withResolvers<void>();
      const { result, rerender, focused, save } = await renderRefused(unique(), {
        held: held.promise,
      });
      const saving = save();
      await saving.entered();
      await act(async () => {
        rerender({ key: "2" });
      });
      held.resolve();
      expect(await saving.settled()).toBe(false);
      await expectToast(result, "config.display_name: must be unique");
      expect(
        result.current.form.get(refused.config.displayName).status.variant,
      ).not.toBe("error");
      expect(focused).not.toHaveBeenCalled();
    });

    it("should leave the field alone when an autosave is refused", async () => {
      const { result, focused } = await renderRefused(unique(), { autoSave: true });
      act(() => result.current.form.set(refused.config.displayName, "Kiln"));
      await waitFor(() => expect(result.current.variant).toBe("error"));
      expect(
        result.current.form.get(refused.config.displayName).status.variant,
      ).not.toBe("error");
      expect(focused).not.toHaveBeenCalled();
    });
  });

  describe("afterSave", () => {
    it("should call the afterSave function after the form is validated and updated successfully", async () => {
      const afterSave = vi.fn();
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "John Doe",
              age: 25,
            },
            schema: formSchema,
            name: "test",
            retrieve: vi.fn().mockReturnValue(null),
            update: vi.fn(),
          })({ query: null, afterSave }),
        { wrapper: Wrapper },
      );
      act(() => {
        result.current.save({ signal: controller.signal });
      });
      await waitFor(() => {
        expect(afterSave).toHaveBeenCalledTimes(1);
      });
    });

    it("should not call afterSave once the form shows another record", async () => {
      const held = Promise.withResolvers<void>();
      const update = vi.fn(async () => await held.promise);
      const afterSave = vi.fn();
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "First", age: 25 },
        schema: formSchema,
        name: "test",
        update,
      });
      const { result, rerender } = renderHook(
        ({ key }: { key: string }) => useForm({ query: { key }, afterSave }),
        { wrapper: Wrapper, initialProps: { key: "1" } },
      );
      const saving = result.current.saveAsync();
      await waitFor(() => expect(update).toHaveBeenCalled());
      rerender({ key: "2" });
      await act(async () => {
        held.resolve();
        await saving;
      });
      expect(afterSave).not.toHaveBeenCalled();
    });

    it("should not call afterSave if the update function fails", async () => {
      const afterSave = vi.fn();
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "John Doe",
              age: 25,
            },
            schema: formSchema,
            name: "test",
            retrieve: vi.fn().mockReturnValue(null),
            update: vi.fn().mockRejectedValue(new Error("Update failed")),
          })({ query: null, afterSave }),
        { wrapper: Wrapper },
      );
      act(() => result.current.save({ signal: controller.signal }));
      await expectAlways(() => expect(afterSave).not.toHaveBeenCalled());
    });

    it("should not call afterSave if the form is not valid", async () => {
      const afterSave = vi.fn();
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "",
              age: -10,
            },
            schema: formSchema,
            name: "test",
            retrieve: vi.fn().mockReturnValue(null),
            update: vi.fn(),
          })({ query: null, afterSave }),
        { wrapper: Wrapper },
      );
      act(() => {
        result.current.save({ signal: controller.signal });
      });
      await waitFor(() => {
        expect(afterSave).not.toHaveBeenCalled();
      });
    });
  });

  describe("autoSave = false", () => {
    it("should allow the caller to modify the form values without calling update", async () => {
      const update = vi.fn();
      const retrieve = vi.fn().mockReturnValue(null);
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "John Doe",
              age: 25,
            },
            schema: formSchema,
            name: "test",
            retrieve,
            update,
          })({ query: null }),
        { wrapper: Wrapper },
      );
      expect(result.current.form.value()).toEqual({
        key: "",
        name: "John Doe",
        age: 25,
      });

      act(() => {
        result.current.form.set(path.name, "Jane Doe");
      });
      expect(result.current.form.value()).toEqual({
        key: "",
        name: "Jane Doe",
        age: 25,
      });
      await waitFor(() => {
        expect(retrieve).not.toHaveBeenCalled();
        expect(update).not.toHaveBeenCalled();
      });
    });
  });

  it("should call update when the form is saved", async () => {
    const update = vi.fn();
    const retrieve = vi.fn().mockReturnValue(null);
    const { result } = renderHook(
      () =>
        Flux.createForm<Params, typeof formSchema>({
          initialValues: {
            key: "",
            name: "John Doe",
            age: 25,
          },
          schema: formSchema,
          name: "test",
          retrieve,
          update,
        })({ query: null }),
      { wrapper: Wrapper },
    );
    act(() => {
      result.current.form.set(path.name, "Jane Doe");
      result.current.save({ signal: controller.signal });
    });
    await waitFor(() => {
      expect(retrieve).not.toHaveBeenCalled();
      expect(update).toHaveBeenCalledTimes(1);
    });
  });

  it("should run one save at a time", async () => {
    const events: string[] = [];
    const gates = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
    const { promise: entered, resolve: enter } = Promise.withResolvers<void>();
    let calls = 0;
    const { result } = renderHook(
      () =>
        Flux.createForm<Params, typeof formSchema>({
          initialValues: { key: "", name: "John Doe", age: 25 },
          schema: formSchema,
          name: "test",
          update: async () => {
            const index = calls++;
            events.push(`start ${index}`);
            enter();
            await gates[index].promise;
            events.push(`end ${index}`);
          },
        })({ query: null }),
      { wrapper: Wrapper },
    );
    const first = result.current.saveAsync({ signal: controller.signal });
    // Issued once the first is running, so it queues instead of joining it.
    await entered;
    const second = result.current.saveAsync({ signal: controller.signal });
    gates[0].resolve();
    await first;
    gates[1].resolve();
    await second;
    expect(events).toEqual(["start 0", "end 0", "start 1", "end 1"]);
  });

  // Holds the first save open, so every save issued after it queues behind it.
  const renderHeldForm = () => {
    const saved: string[] = [];
    const { promise: entered, resolve: enter } = Promise.withResolvers<void>();
    const { promise: held, resolve: release } = Promise.withResolvers<void>();
    const { result } = renderHook(
      () =>
        Flux.createForm<Params, typeof formSchema>({
          initialValues: { key: "", name: "John Doe", age: 25 },
          schema: formSchema,
          name: "test",
          update: async ({ get }) => {
            saved.push(get(path.name).value);
            if (saved.length > 1) return;
            enter();
            await held;
          },
        })({ query: null }),
      { wrapper: Wrapper },
    );
    return { result, saved, entered, release };
  };

  it("should join a queued save rather than write twice", async () => {
    const { result, saved, entered, release } = renderHeldForm();
    const running = result.current.saveAsync({ signal: controller.signal });
    await entered;
    act(() => result.current.form.set(path.name, "Jane"));
    const queued = result.current.saveAsync({ signal: controller.signal });
    act(() => result.current.form.set(path.name, "Janet"));
    const joined = result.current.saveAsync({ signal: controller.signal });
    await act(async () => release());
    expect(await running).toBe(true);
    expect(await queued).toBe(true);
    expect(await joined).toBe(true);
    expect(saved).toEqual(["John Doe", "Janet"]);
  });

  it("should queue a save issued under another signal rather than join", async () => {
    const { result, saved, entered, release } = renderHeldForm();
    const other = new AbortController();
    const running = result.current.saveAsync({ signal: controller.signal });
    await entered;
    const queued = result.current.saveAsync({ signal: controller.signal });
    const separate = result.current.saveAsync({ signal: other.signal });
    await act(async () => release());
    expect(await running).toBe(true);
    expect(await queued).toBe(true);
    expect(await separate).toBe(true);
    expect(saved).toHaveLength(3);
  });

  it("should drop a queued save when the form re-points at another record", async () => {
    const cats: Record<string, z.infer<typeof formSchema>> = {
      "1": { key: "1", name: "Apple Cat", age: 30 },
      "2": { key: "2", name: "Banana Cat", age: 12 },
    };
    const saved: string[] = [];
    const { promise: entered, resolve: enter } = Promise.withResolvers<void>();
    const { promise: held, resolve: release } = Promise.withResolvers<void>();
    const useForm = Flux.createForm<Params, typeof formSchema>({
      initialValues: { key: "", name: "", age: 0 },
      schema: formSchema,
      name: "test",
      retrieve: async ({ query: { key } }) => cats[key as string],
      // Holds the first save open past the re-point, so the second one queues.
      update: async ({ value }) => {
        saved.push(value().name);
        if (saved.length > 1) return;
        enter();
        await held;
      },
    });
    const { result, rerender } = await renderHookSuspended(
      ({ key }: { key: string }) => useForm({ query: { key } }),
      { wrapper: Wrapper, initialProps: { key: "1" } },
    );
    const first = result.current.saveAsync({ signal: controller.signal });
    await entered;
    const second = result.current.saveAsync({ signal: controller.signal });
    await act(async () => {
      rerender({ key: "2" });
    });
    await act(async () => release());
    expect(await first).toBe(true);
    expect(await second).toBe(false);
    expect(saved).toEqual(["Apple Cat"]);
  });

  describe("autoSave = true", () => {
    it("should call update when any form values are modified", async () => {
      const update = vi.fn();
      const retrieve = vi.fn().mockReturnValue(null);
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: {
              key: "",
              name: "John Doe",
              age: 25,
            },
            schema: formSchema,
            name: "test",
            retrieve,
            update: ({ get }) => update(get(path.name).value),
          })({ query: null, autoSave: true }),
        { wrapper: Wrapper },
      );
      act(() => {
        result.current.form.set(path.name, "Jane Doe");
      });
      await waitFor(() => {
        expect(retrieve).not.toHaveBeenCalled();
        expect(update).toHaveBeenCalledTimes(1);
        expect(update).toHaveBeenCalledWith("Jane Doe");
      });
    });

    it("should not call update when initial values are resolved via retrieve", async () => {
      const update = vi.fn();
      const retrieve = vi.fn().mockResolvedValue({
        key: "123",
        name: "Apple Cat",
        age: 30,
      });
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: {
          key: "",
          name: "",
          age: 0,
        },
        schema: formSchema,
        name: "test",
        retrieve,
        update: ({ value }) => update(value.name),
      });
      await renderHookSuspended(
        () => useForm({ query: { key: "123" }, autoSave: true }),
        { wrapper: Wrapper },
      );
      await waitFor(() => {
        expect(retrieve).toHaveBeenCalledTimes(1);
        expect(update).not.toHaveBeenCalled();
      });
    });

    it("should batch a burst of changes into one update by default", async () => {
      const update = vi.fn();
      const { result } = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: { key: "", name: "John Doe", age: 25 },
            schema: formSchema,
            name: "test",
            update: ({ get }) => update(get(path.name).value),
          })({ query: null, autoSave: true }),
        { wrapper: Wrapper },
      );
      act(() => {
        result.current.form.set(path.name, "J");
        result.current.form.set(path.name, "Ja");
        result.current.form.set(path.name, "Jane");
      });
      await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
      await expectAlways(() => expect(update).toHaveBeenCalledTimes(1), SETTLE);
      expect(update).toHaveBeenCalledWith("Jane");
    });
  });

  describe("autoSaveDebounce", () => {
    const renderDebouncedForm = () => {
      const update = vi.fn();
      const rendered = renderHook(
        () =>
          Flux.createForm<Params, typeof formSchema>({
            initialValues: { key: "", name: "John Doe", age: 25 },
            schema: formSchema,
            name: "test",
            update: ({ get }) => update(get(path.name).value),
          })({ query: null, autoSave: true, autoSaveDebounce: DEBOUNCE }),
        { wrapper: Wrapper },
      );
      return { ...rendered, update };
    };

    it("should collapse a burst of changes into a single update", async () => {
      const { result, update } = renderDebouncedForm();
      act(() => {
        result.current.form.set(path.name, "J");
        result.current.form.set(path.name, "Ja");
        result.current.form.set(path.name, "Jane");
      });
      await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
      expect(update).toHaveBeenCalledWith("Jane");
      await expectAlways(() => expect(update).toHaveBeenCalledTimes(1), SETTLE);
    });

    it("should not autosave an edit that an explicit save already sent", async () => {
      const { result, update } = renderDebouncedForm();
      act(() => result.current.form.set(path.name, "Jane"));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(update).toHaveBeenCalledWith("Jane");
      await expectAlways(() => expect(update).toHaveBeenCalledTimes(1), SETTLE);
    });

    it("should flush a pending update when the form unmounts", async () => {
      const { result, update, unmount } = renderDebouncedForm();
      act(() => {
        result.current.form.set(path.name, "Jane Doe");
      });
      unmount();
      await waitFor(() => expect(update).toHaveBeenCalledWith("Jane Doe"));
    });
  });

  describe("abandon", () => {
    // Hands back the abandon handle the form passes to its listeners, so the
    // tests can play the record being deleted out from under the form.
    const createAbandonableForm = () => {
      const update = vi.fn();
      let abandon = (): void => {};
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "John Doe", age: 25 },
        schema: formSchema,
        name: "test",
        update: ({ get }) => update(get(path.name).value),
        mountListeners: (params) => {
          abandon = params.abandon;
          return () => {};
        },
      });
      return { update, useForm, abandon: () => abandon() };
    };

    // Debounced so a save is genuinely queued when the record is abandoned.
    const renderAbandonableForm = () => {
      const { update, useForm, abandon } = createAbandonableForm();
      const rendered = renderHook(
        () =>
          useForm({
            query: { key: "123" },
            autoSave: true,
            autoSaveDebounce: DEBOUNCE,
          }),
        { wrapper: Wrapper },
      );
      return { ...rendered, update, abandon };
    };

    it("should autosave while the record still exists", async () => {
      const { result, update } = renderAbandonableForm();
      act(() => result.current.form.set(path.name, "Jane Doe"));
      await waitFor(() => expect(update).toHaveBeenCalledWith("Jane Doe"));
    });

    it("should drop a pending autosave when the record is abandoned", async () => {
      const { result, update, abandon } = renderAbandonableForm();
      act(() => result.current.form.set(path.name, "Jane Doe"));
      act(() => abandon());
      await expectAlways(() => expect(update).not.toHaveBeenCalled(), SETTLE);
    });

    it("should ignore later changes once the record is abandoned", async () => {
      const { result, update, abandon } = renderAbandonableForm();
      act(() => abandon());
      act(() => result.current.form.set(path.name, "Jane Doe"));
      await expectAlways(() => expect(update).not.toHaveBeenCalled(), SETTLE);
    });

    it("should autosave again once the form re-points at another record", async () => {
      const { update, useForm, abandon } = createAbandonableForm();
      const { result, rerender } = renderHook(
        ({ key }: { key: string }) =>
          useForm({ query: { key }, autoSave: true, autoSaveDebounce: DEBOUNCE }),
        { wrapper: Wrapper, initialProps: { key: "123" } },
      );
      act(() => abandon());
      rerender({ key: "456" });
      act(() => result.current.form.set(path.name, "Jane Doe"));
      await waitFor(() => expect(update).toHaveBeenCalledWith("Jane Doe"));
    });

    it("should not flush a pending autosave on unmount after abandoning", async () => {
      const { result, update, abandon, unmount } = renderAbandonableForm();
      act(() => result.current.form.set(path.name, "Jane Doe"));
      act(() => abandon());
      unmount();
      await expectAlways(() => expect(update).not.toHaveBeenCalled(), SETTLE);
    });

    it("should abort a save already running when the record is abandoned", async () => {
      const { update, useForm, abandon } = createAbandonableForm();
      const { promise: entered, resolve: enter } = Promise.withResolvers<void>();
      const { promise: held, resolve: release } = Promise.withResolvers<void>();
      const { result } = renderHook(
        () =>
          useForm({
            query: { key: "123" },
            autoSave: true,
            autoSaveDebounce: DEBOUNCE,
            // Holds the save open past the delete, so abandon lands mid-flight.
            beforeSave: async () => {
              enter();
              await held;
              return true;
            },
          }),
        { wrapper: Wrapper },
      );
      act(() => result.current.form.set(path.name, "Jane Doe"));
      await entered;
      act(() => abandon());
      await act(async () => release());
      await expectAlways(() => expect(update).not.toHaveBeenCalled(), SETTLE);
    });
  });

  describe("listeners", () => {
    // Renders a form whose listener sets the name of a label, then renames the label.
    const renderRenamed = async () => {
      const lbl = await client.labels.create({
        name: "Initial Name",
        color: { type: "fixed", value: color.construct("#000000") },
      });

      const initialValues = {
        key: lbl.key.toString(),
        name: "Initial Name",
        age: 25,
      };

      const retrieve = async () => initialValues;
      const update = vi.fn();

      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: {
          key: lbl.key.toString(),
          name: "",
          age: 0,
        },
        schema: formSchema,
        name: "test",
        retrieve,
        update,
        mountListeners: ({ client, set }) =>
          client.labels.watch(lbl.key).onChange((result) => {
            if (query.isLive(result)) set(path.name, result.name);
          }),
      });

      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: lbl.key } }),
        { wrapper: Wrapper },
      );

      await waitFor(() => {
        expect(result.current.form.value()).toEqual(initialValues);
        expect(result.current.variant).toEqual("success");
      });

      await act(async () => {
        await client.labels.dispatch(
          lbl.key,
          label.set({ path: ["name"], value: "Updated Label Name" }),
        );
      });
      return result;
    };

    it("should correctly update the form data when the listener receives changes", async () => {
      const result = await renderRenamed();
      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("Updated Label Name");
        expect(result.current.variant).toEqual("success");
      });
    });

    it("should not mark form fields as touched when setting them view the listener", async () => {
      const result = await renderRenamed();
      await waitFor(() => {
        expect(result.current.form.value().name).toEqual("Updated Label Name");
        expect(result.current.variant).toEqual("success");
        expect(result.current.form.get(path.name).touched).toBe(false);
      });
    });

    it("should keep an edit waiting on its autosave when a listener writes the pre-edit value", async () => {
      const initialValues = { key: "1", name: "Initial Name", age: 25 };
      let saved: string | undefined;
      const update = vi.fn(
        async ({ value }: { value: () => z.infer<typeof formSchema> }) => {
          saved = value().name;
        },
      );
      let listenerSet!: Form.SetFunc;

      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => initialValues,
        update,
        mountListeners: ({ set }) => {
          listenerSet = set;
          return () => {};
        },
      });

      const { result } = await renderHookSuspended(
        () =>
          useForm({
            query: { key: "1" },
            autoSave: true,
            autoSaveDebounce: DEBOUNCE,
          }),
        { wrapper: Wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));

      act(() => result.current.form.set(path.name, "Edited Name"));
      act(() => listenerSet(path.name, "Initial Name"));

      await waitFor(() => expect(update).toHaveBeenCalled());
      expect(saved).toEqual("Edited Name");
      expect(result.current.form.value().name).toEqual("Edited Name");
    });

    it("should apply a listener write to a field once its edit is saved", async () => {
      let listenerSet!: Form.SetFunc;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => ({ key: "1", name: "Initial Name", age: 25 }),
        update: async () => {},
        mountListeners: ({ set }) => {
          listenerSet = set;
          return () => {};
        },
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "1" } }),
        { wrapper: Wrapper },
      );
      act(() => result.current.form.set(path.name, "Edited Name"));
      await act(async () => {
        await result.current.saveAsync();
      });
      act(() => listenerSet(path.name, "Remote Name"));
      expect(result.current.form.value().name).toEqual("Remote Name");
    });
  });

  it("should stay abandoned when the record goes again after a live reset", async () => {
    const initial = { key: "1", name: "First", age: 25 };
    const update = vi.fn();
    let notify!: () => void;
    const useForm = Flux.createForm<Params, typeof formSchema>({
      initialValues: initial,
      name: "test",
      schema: formSchema,
      update,
      mountListeners: ({ abandon, reset }) => {
        notify = () => {
          abandon();
          reset(initial);
          abandon();
        };
        return () => {};
      },
    });
    const { result } = renderHook(() => useForm({ query: { key: "1" } }), {
      wrapper: Wrapper,
    });
    act(() => notify());
    await act(async () => expect(await result.current.saveAsync()).toBe(false));
    expect(update).not.toHaveBeenCalled();
  });

  it("should take a fresh draft when an abandoned record comes back", async () => {
    const initial = { key: "1", name: "First", age: 25 };
    const update = vi.fn();
    let listener!: { abandon: () => void; reset: (next: typeof initial) => void };
    const useForm = Flux.createForm<Params, typeof formSchema>({
      initialValues: initial,
      name: "test",
      schema: formSchema,
      update: async ({ value }) => update(value()),
      mountListeners: ({ abandon, reset }) => {
        listener = { abandon, reset };
        return () => {};
      },
    });
    const { result } = renderHook(() => useForm({ query: { key: "1" } }), {
      wrapper: Wrapper,
    });
    act(() => result.current.form.set(path.name, "Edited"));
    act(() => listener.abandon());
    act(() => listener.reset({ ...initial, age: 33 }));
    expect(result.current.form.value()).toEqual({ ...initial, age: 33 });
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    expect(update).toHaveBeenCalledExactlyOnceWith({ ...initial, age: 33 });
  });

  it("should keep the draft of a form with no query when the client changes", () => {
    const next = createTestClient();
    const useForm = Flux.createForm<Params, typeof formSchema>({
      initialValues: { key: "", name: "", age: 25 },
      name: "test",
      schema: formSchema,
      update: vi.fn(),
    });
    let form!: Form.UseReturn<typeof formSchema>;
    const Display = () => {
      const { form: f } = useForm({ query: null });
      useLayoutEffect(() => {
        form = f;
      });
      return null;
    };
    const tree = (c: typeof client) => (
      <Synnax.TestProvider client={c}>
        <Display />
      </Synnax.TestProvider>
    );
    const { rerender } = render(tree(client), { wrapper: Wrapper });
    act(() => form.set(path.name, "Draft"));
    rerender(tree(next));
    expect(form.value().name).toBe("Draft");
  });

  it.each(["record", "client"])(
    "should ignore stale listeners and saves after switching %s and returning",
    async (change) => {
      const first = { key: "1", name: "First", age: 25 };
      const next = createTestClient();
      const writes = vi.fn();
      let stale: ((deleted: boolean) => void) | undefined;
      let save!: () => Promise<boolean>;
      let oldSave: (() => Promise<boolean>) | undefined;
      let read!: () => typeof first;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: first,
        schema: formSchema,
        name: "test",
        getCached: ({ client: c, query: { key = first.key } }) =>
          c === client && key === first.key ? first : { ...first, key, name: "Next" },
        update: async ({ value }) => {
          writes(value());
        },
        mountListeners: ({ reset, set, abandon }) => {
          stale ??= (deleted) => {
            reset({ ...first, name: "Stale" });
            set(path.age, 70);
            if (deleted) abandon();
          };
          return () => {};
        },
      });
      const Display = ({ visit }: { visit: number }) => {
        const key = change === "record" && visit === 1 ? "2" : first.key;
        const { form, saveAsync } = useForm({ query: { key } });
        useLayoutEffect(() => {
          read = form.value;
          save = saveAsync;
          oldSave ??= saveAsync;
        });
        // The first listener is still attached until passive effects run.
        useLayoutEffect(() => {
          if (visit !== 0) stale?.(visit === 1);
        }, [visit]);
        return null;
      };
      const tree = (visit: number) => (
        <Synnax.TestProvider
          client={change === "client" && visit === 1 ? next : client}
        >
          <Display visit={visit} />
        </Synnax.TestProvider>
      );
      const { rerender } = render(tree(0), { wrapper: Wrapper });
      for (const visit of [1, 2]) {
        rerender(tree(visit));
        expect
          .soft(read())
          .toMatchObject({ name: visit === 1 ? "Next" : "First", age: 25 });
        await act(async () => {
          expect.soft(await oldSave?.()).toBe(false);
          expect.soft(await save()).toBe(true);
        });
      }
      expect(writes).toHaveBeenCalledTimes(2);
    },
  );

  describe("a lost dispatch", () => {
    const initial = { key: "1", name: "First", age: 25 };
    const renderDraft = (
      send: () => Promise<void>,
      beforeSave?: () => Promise<boolean>,
    ) => {
      const writes: Array<typeof initial> = [];
      let reset!: (next: typeof initial) => void;
      let abandon!: () => void;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        name: "test",
        schema: formSchema,
        initialValues: initial,
        getCached: () => initial,
        update: async ({ value }) => {
          writes.push(value());
          await send();
        },
        mountListeners: (listeners) => {
          ({ reset, abandon } = listeners);
          return () => {};
        },
      });
      const hook = renderHook(
        () =>
          useForm({
            query: { key: initial.key },
            autoSave: true,
            autoSaveDebounce: DEBOUNCE,
            beforeSave,
          }),
        { wrapper: Wrapper },
      );
      const edit = (name: string) =>
        act(() => hook.result.current.form.set(path.name, name));
      const receive = (next: typeof initial) => act(() => reset(next));
      return { ...hook, writes, edit, receive, remove: () => act(() => abandon()) };
    };

    const advance = async () => {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(DEBOUNCE.milliseconds);
      });
    };

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("should consume an autosave queued while an explicit save validates", async () => {
      const held = Promise.withResolvers<boolean>();
      const draft = renderDraft(
        async () => {
          throw new Unreachable();
        },
        () => held.promise,
      );
      draft.edit("Second");
      const saving = draft.result.current.saveAsync();
      await advance();
      draft.edit("Third");
      await act(async () => {
        held.resolve(true);
        expect(await saving).toBe(false);
      });
      await advance();
      expect(draft.result.current.variant).toBe("error");
      expect(draft.writes).toEqual([{ ...initial, name: "Third" }]);
      draft.receive({ ...initial, age: 33 });
      await advance();
      draft.receive({ ...initial, age: 34 });
      draft.unmount();
      await advance();
      expect(draft.writes).toEqual([
        { ...initial, name: "Third" },
        { ...initial, name: "Third", age: 33 },
      ]);
    });

    it("should show the value of a writer that replaced a saved edit", async () => {
      const reply = Promise.withResolvers<void>();
      const draft = renderDraft(() => reply.promise);
      draft.edit("Second");
      await advance();
      draft.receive({ ...initial, name: "Second" });
      draft.receive({ ...initial, name: "Third" });
      await act(async () => reply.resolve());
      expect(draft.result.current.form.value().name).toBe("Third");
      expect(draft.result.current.variant).toBe("success");
      await advance();
      expect(draft.writes).toHaveLength(1);
    });

    it("should end on the saved edit when an earlier change arrives during its save", async () => {
      const reply = Promise.withResolvers<void>();
      const draft = renderDraft(() => reply.promise);
      draft.edit("Second");
      await advance();
      draft.receive({ ...initial, name: "Second" });
      draft.receive({ ...initial, name: "Third" });
      await act(async () => reply.resolve());
      draft.receive({ ...initial, name: "Second" });
      await advance();
      expect(draft.result.current.form.value().name).toBe("Second");
      expect(draft.result.current.form.get(path.name).touched).toBe(false);
      expect(draft.result.current.variant).toBe("success");
      expect(draft.writes).toHaveLength(1);
    });

    it("should keep a newer edit when the lost value arrives as it is typed", async () => {
      const reply = Promise.withResolvers<void>();
      const draft = renderDraft(() => reply.promise);
      draft.edit("Second");
      await advance();
      draft.edit("Third");
      await act(async () => reply.reject(new Unreachable()));
      await act(async () => draft.receive({ ...initial, name: "Second" }));
      await advance();
      expect(draft.writes.map(({ name }) => name)).toEqual(["Second", "Third"]);
    });

    it("should clear the error when the record takes the lost value", async () => {
      const draft = renderDraft(async () => {
        throw new Unreachable();
      });
      draft.edit("Second");
      await advance();
      expect(draft.result.current.variant).toBe("error");
      draft.receive({ ...initial, name: "Second" });
      expect(draft.result.current.variant).toBe("success");
      await advance();
      expect(draft.writes).toHaveLength(1);
    });

    describe("to a value that another writer changed", () => {
      const renderHeld = async (failures = 1) => {
        const send = vi.fn(async () => {});
        for (let i = 0; i < failures; i++)
          send.mockRejectedValueOnce(new Unreachable());
        const draft = renderDraft(send);
        draft.edit("Second");
        await advance();
        await act(async () => draft.receive({ ...initial, name: "Third" }));
        return draft;
      };

      it("should keep the draft and its error, and not send it again", async () => {
        const draft = await renderHeld();
        await act(async () => draft.receive({ ...initial, name: "Third", age: 33 }));
        await advance();
        expect(draft.writes).toHaveLength(1);
        expect(draft.result.current.form.value().name).toBe("Second");
        expect(draft.result.current.form.get(path.name).touched).toBe(true);
        expect(draft.result.current.variant).toBe("error");
      });

      it("should not hand the draft to an autosave of another field", async () => {
        const draft = await renderHeld();
        act(() => draft.result.current.form.set(path.age, 40));
        await advance();
        expect(draft.writes.slice(1)).toEqual([{ ...initial, name: "Third", age: 40 }]);
        await act(async () => draft.receive({ ...initial, name: "Third", age: 40 }));
        expect(draft.result.current.form.value()).toEqual({
          ...initial,
          name: "Second",
          age: 40,
        });
        expect(draft.result.current.variant).toBe("error");
      });

      it("should send a new edit of the field", async () => {
        const draft = await renderHeld();
        draft.edit("Fourth");
        await advance();
        expect(draft.writes.slice(1)).toEqual([{ ...initial, name: "Fourth" }]);
        expect(draft.result.current.variant).toBe("success");
      });

      it("should send the draft on an explicit save", async () => {
        const draft = await renderHeld();
        await act(async () => {
          expect(await draft.result.current.saveAsync()).toBe(true);
        });
        expect(draft.writes.slice(1)).toEqual([{ ...initial, name: "Second" }]);
        expect(draft.result.current.variant).toBe("success");
      });

      it("should clear the error when the record takes the draft", async () => {
        const draft = await renderHeld();
        draft.receive({ ...initial, name: "Second" });
        expect(draft.result.current.variant).toBe("success");
      });

      it("should not send the draft when the form closes", async () => {
        const draft = await renderHeld();
        act(() => draft.result.current.form.set(path.age, 40));
        draft.unmount();
        await advance();
        expect(draft.writes.slice(1)).toEqual([{ ...initial, name: "Third", age: 40 }]);
      });

      it("should clear the error when the record takes the draft and a later lost edit", async () => {
        const draft = await renderHeld(2);
        act(() => draft.result.current.form.set(path.age, 40));
        await advance();
        expect(draft.result.current.variant).toBe("error");
        draft.receive({ ...initial, name: "Second", age: 40 });
        expect(draft.result.current.variant).toBe("success");
      });

      it("should hold an edit when the change lands during its send", async () => {
        const reply = Promise.withResolvers<void>();
        const draft = renderDraft(() => reply.promise);
        draft.edit("Second");
        await advance();
        draft.receive({ ...initial, name: "Third" });
        await act(async () => reply.reject(new Unreachable()));
        await act(async () => draft.receive({ ...initial, name: "Third", age: 33 }));
        await advance();
        expect(draft.writes).toHaveLength(1);
        expect(draft.result.current.form.value().name).toBe("Second");
        expect(draft.result.current.variant).toBe("error");
      });
    });

    it("should let a later edit keep its timer when the lost value arrives", async () => {
      const draft = renderDraft(async () => {
        throw new Unreachable();
      });
      draft.edit("Second");
      await advance();
      draft.edit("Third");
      await act(async () => draft.receive({ ...initial, name: "Second", age: 33 }));
      expect(draft.writes).toHaveLength(1);
      await advance();
      expect(draft.writes[1]).toEqual({ ...initial, name: "Third", age: 33 });
    });

    it("should not retry a failed edit on unmount after a live reset", async () => {
      const draft = renderDraft(async () => {
        throw new Unreachable();
      });
      draft.edit("Second");
      await advance();
      draft.receive({ ...initial, age: 33 });
      draft.unmount();
      await advance();
      expect(draft.writes).toHaveLength(1);
    });

    it("should not retry an edit that the Core refused", async () => {
      const draft = renderDraft(async () => {
        throw new ValidationError("refused");
      });
      draft.edit("Second");
      await advance();
      draft.receive({ ...initial, age: 33 });
      await advance();
      expect(draft.writes).toHaveLength(1);
      expect(draft.result.current.form.value()).toEqual({
        ...initial,
        name: "Second",
        age: 33,
      });
    });

    it("should leave a newer edit on its own timer behind a slow dispatch", async () => {
      const held = Promise.withResolvers<void>();
      const draft = renderDraft(() => held.promise);
      draft.edit("Second");
      await advance();
      draft.edit("Third");
      await advance();
      draft.edit("Fourth");
      await act(async () => held.reject(new Unreachable()));
      expect(draft.writes).toHaveLength(1);
      await advance();
      expect(draft.writes.map(({ name }) => name)).toEqual(["Second", "Fourth"]);
    });

    it("should retire a matched edit before another writer changes it", async () => {
      const draft = renderDraft(async () => {
        throw new Unreachable();
      });
      draft.edit("Second");
      await advance();
      draft.receive({ ...initial, name: "Second" });
      draft.receive({ ...initial, name: "Third" });
      await advance();
      expect(draft.writes).toHaveLength(1);
      expect(draft.result.current.form.value().name).toBe("Third");
    });

    it("should drop a retry when the record disappears during validation", async () => {
      const held = Promise.withResolvers<boolean>();
      const before = vi
        .fn(async () => true)
        .mockResolvedValueOnce(true)
        .mockImplementationOnce(() => held.promise);
      const draft = renderDraft(async () => {
        throw new Unreachable();
      }, before);
      draft.edit("Second");
      await advance();
      await act(async () => draft.receive({ ...initial, age: 33 }));
      expect(before).toHaveBeenCalledTimes(2);
      draft.remove();
      await act(async () => held.resolve(true));
      expect(draft.writes).toHaveLength(1);
    });
  });

  describe("a remote reset during an unsaved edit", () => {
    const INITIAL = { key: "1", name: "Initial Name", age: 25 };

    const renderResetForm = async () => {
      let listenerReset!: (values: z.infer<typeof formSchema>) => void;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => INITIAL,
        update: async () => {},
        mountListeners: ({ reset }) => {
          listenerReset = reset;
          return () => {};
        },
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "1" } }),
        { wrapper: Wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(path.name, "Edited Name"));
      return {
        result,
        listenerReset: (values: z.infer<typeof formSchema>) => listenerReset(values),
      };
    };

    it("should keep the edit touched when the reset leaves the values equal", async () => {
      const { result, listenerReset } = await renderResetForm();
      act(() => listenerReset({ ...INITIAL }));
      expect(result.current.form.value().name).toEqual("Edited Name");
      expect(result.current.form.get(path.name).touched).toBe(true);
    });

    it("should take the remote values as the baseline", async () => {
      const { result, listenerReset } = await renderResetForm();
      act(() => listenerReset({ ...INITIAL, age: 30 }));
      expect(result.current.form.value()).toEqual({
        key: "1",
        name: "Edited Name",
        age: 30,
      });
      act(() => result.current.form.set(path.name, "Initial Name"));
      expect(result.current.form.get(path.name).touched).toBe(false);
    });
  });

  describe("a remote change during a pending edit", () => {
    const listSchema = z.object({
      key: z.string(),
      channels: z.array(z.object({ key: z.string(), port: z.number() })),
      extra: z.object({ x: z.number() }).optional(),
    });
    type List = z.infer<typeof listSchema>;
    const { channels, extra } = deep.path<List>();
    const INITIAL: List = {
      key: "1",
      channels: [
        { key: "a", port: 1 },
        { key: "ns=1;s=x.y", port: 2 },
      ],
    };

    // The form never saves, so each edit stays pending.
    const renderListForm = async () => {
      let listenerSet!: Form.SetFunc;
      let listenerReset!: (values: List) => void;
      const useForm = Flux.createForm<Params, typeof listSchema>({
        initialValues: { key: "1", channels: [] },
        schema: listSchema,
        name: "test",
        retrieve: async () => INITIAL,
        update: async () => {},
        mountListeners: ({ set, reset }) => {
          listenerSet = set;
          listenerReset = reset;
          return () => {};
        },
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "1" } }),
        { wrapper: Wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      return {
        result,
        listenerSet: (values: List["channels"]) => listenerSet(channels, values),
        listenerReset: (values: List) => listenerReset(values),
      };
    };

    it("should drop a pending edit to an entry a remote reset removed", async () => {
      const { result, listenerReset } = await renderListForm();
      act(() => result.current.form.set(channels.a.port, 5));
      const remote = { key: "1", channels: [{ key: "ns=1;s=x.y", port: 2 }] };
      act(() => listenerReset(remote));
      expect(result.current.form.value()).toEqual(remote);
    });

    it("should keep a pending edit to an entry a remote reset kept", async () => {
      const { result, listenerReset } = await renderListForm();
      act(() => result.current.form.set(channels.a.port, 5));
      act(() =>
        listenerReset({
          key: "1",
          channels: [
            { key: "a", port: 1 },
            { key: "ns=1;s=x.y", port: 9 },
          ],
        }),
      );
      expect(result.current.form.value().channels).toEqual([
        { key: "a", port: 5 },
        { key: "ns=1;s=x.y", port: 9 },
      ]);
    });

    it("should drop a pending edit to an entry with a dot in its key that a remote reset removed", async () => {
      const { result, listenerReset } = await renderListForm();
      act(() => result.current.form.set(channels["ns=1;s=x.y"].port, 7));
      const remote = { key: "1", channels: [{ key: "a", port: 1 }] };
      act(() => listenerReset(remote));
      expect(result.current.form.value()).toEqual(remote);
    });

    it("should drop a pending edit when a remote write replaces the list without the entry", async () => {
      const { result, listenerSet } = await renderListForm();
      act(() => result.current.form.set(channels.a.port, 5));
      const remote = [{ key: "ns=1;s=x.y", port: 2 }];
      act(() => listenerSet(remote));
      expect(result.current.form.value().channels).toEqual(remote);
    });

    it("should drop a pending edit when a remote reset empties the list", async () => {
      const { result, listenerReset } = await renderListForm();
      act(() => result.current.form.set(channels.a.port, 5));
      act(() => listenerReset({ key: "1", channels: [] }));
      expect(result.current.form.value().channels).toEqual([]);
    });

    it("should keep a pending edit under an object the remote value lacks", async () => {
      const { result, listenerReset } = await renderListForm();
      act(() => result.current.form.set(deep.present(extra).x, 3));
      act(() => listenerReset(INITIAL));
      expect(result.current.form.value().extra).toEqual({ x: 3 });
    });
  });

  describe("edits made while a save runs", () => {
    type Values = z.infer<typeof formSchema>;
    const INITIAL: Values = { key: "1", name: "Initial Name", age: 25 };

    // Holds the first save open. Each save writes back the values it sent, as a record
    // whose update resets the form from the Core's response does.
    const renderInFlightForm = async () => {
      const saved: Values[] = [];
      const stored: Array<Values | undefined> = [];
      const entered = Promise.withResolvers<void>();
      const held = Promise.withResolvers<void>();
      let listenerReset!: (values: Values) => void;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => INITIAL,
        update: async ({ value, reset, stored: read }) => {
          const sent = value();
          saved.push(sent);
          stored.push(read);
          if (saved.length === 1) {
            entered.resolve();
            await held.promise;
          }
          reset(sent);
        },
        mountListeners: ({ reset }) => {
          listenerReset = reset;
          return () => {};
        },
      });
      const { result } = await renderHookSuspended(
        () =>
          useForm({
            query: { key: "1" },
            autoSave: true,
            autoSaveDebounce: DEBOUNCE,
          }),
        { wrapper: Wrapper },
      );
      act(() => result.current.form.set(path.name, "First Edit"));
      await act(async () => await entered.promise);
      return {
        result,
        saved,
        stored,
        release: held.resolve,
        listenerReset: (values: Values) => listenerReset(values),
      };
    };

    it("should keep the edit when the running save writes back what it sent", async () => {
      const { result, saved, release } = await renderInFlightForm();
      act(() => result.current.form.set(path.age, 40));
      await act(async () => release());
      await waitFor(() => expect(saved).toHaveLength(2));
      expect(saved[1]).toEqual({ key: "1", name: "First Edit", age: 40 });
      expect(result.current.form.value()).toEqual(saved[1]);
    });

    it("should keep the edit when a listener writes what the running save sent", async () => {
      const { result, saved, release, listenerReset } = await renderInFlightForm();
      act(() => result.current.form.set(path.age, 40));
      act(() => listenerReset({ key: "1", name: "First Edit", age: 25 }));
      expect(result.current.form.value().age).toEqual(40);
      await act(async () => release());
      await waitFor(() => expect(saved).toHaveLength(2));
      expect(saved[1].age).toEqual(40);
    });

    it("should keep the sent edit when a listener writes the pre-edit value", async () => {
      const { result, stored, release, listenerReset } = await renderInFlightForm();
      // A listener gets a new object from the Core, never the one the form read.
      act(() => listenerReset({ ...INITIAL }));
      expect(result.current.form.value().name).toEqual("First Edit");
      await act(async () => release());
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(stored[1]?.name).toEqual("First Edit");
    });

    it("should store a listener reset that lands while a save runs", async () => {
      const { result, stored, release, listenerReset } = await renderInFlightForm();
      const remote = { key: "1", name: "First Edit", age: 30 };
      act(() => listenerReset(remote));
      await act(async () => release());
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(stored).toEqual([INITIAL, remote]);
    });

    it("should apply a listener write once every edit is saved", async () => {
      const { result, release, listenerReset } = await renderInFlightForm();
      await act(async () => release());
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const remote = { key: "1", name: "Remote Name", age: 30 };
      act(() => listenerReset(remote));
      expect(result.current.form.value()).toEqual(remote);
    });

    it.each([null, undefined])(
      "should keep a field cleared to %s while a save runs",
      async (cleared) => {
        const noteSchema = z.object({
          key: z.string(),
          name: z.string(),
          note: z.string().nullish(),
        });
        type Note = z.infer<typeof noteSchema>;
        const saved: Note[] = [];
        const entered = Promise.withResolvers<void>();
        const held = Promise.withResolvers<void>();
        const useForm = Flux.createForm<Params, typeof noteSchema>({
          initialValues: { key: "1", name: "", note: "" },
          schema: noteSchema,
          name: "test",
          retrieve: async () => ({ key: "1", name: "Initial Name", note: "Old Note" }),
          update: async ({ value, reset }) => {
            const sent = value();
            saved.push(sent);
            if (saved.length === 1) {
              entered.resolve();
              await held.promise;
            }
            reset(sent);
          },
        });
        const { result } = await renderHookSuspended(
          () =>
            useForm({
              query: { key: "1" },
              autoSave: true,
              autoSaveDebounce: DEBOUNCE,
            }),
          { wrapper: Wrapper },
        );
        act(() => result.current.form.set(path.name, "First Edit"));
        await act(async () => await entered.promise);
        act(() => result.current.form.set(noted.note, cleared));
        await act(async () => held.resolve());
        await waitFor(() => expect(saved).toHaveLength(2));
        expect(saved[1].note).toBe(cleared);
        expect(result.current.form.value().note).toBe(cleared);
      },
    );

    it("should keep the edit when the running save fails", async () => {
      const failed = Promise.withResolvers<void>();
      let listenerReset!: (values: Values) => void;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "1", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async () => INITIAL,
        update: async () => {
          await failed.promise;
          throw new Error("save failed");
        },
        mountListeners: ({ reset }) => {
          listenerReset = reset;
          return () => {};
        },
      });
      const { result } = await renderHookSuspended(
        () => useForm({ query: { key: "1" } }),
        { wrapper: Wrapper },
      );
      act(() => result.current.form.set(path.name, "Edited Name"));
      let saving!: Promise<boolean>;
      act(() => {
        saving = result.current.saveAsync();
      });
      failed.resolve();
      await act(async () => expect(await saving).toBe(false));
      act(() => listenerReset(INITIAL));
      expect(result.current.form.value().name).toEqual("Edited Name");
    });

    it("should not keep the edit of a save that failed after the form re-pointed", async () => {
      const failed = Promise.withResolvers<void>();
      const entered = Promise.withResolvers<void>();
      let listenerReset!: (values: Values) => void;
      const useForm = Flux.createForm<Params, typeof formSchema>({
        initialValues: { key: "", name: "", age: 0 },
        schema: formSchema,
        name: "test",
        retrieve: async ({ query: { key } }) => ({
          key: key as string,
          name: `Record ${key}`,
          age: 25,
        }),
        update: async () => {
          entered.resolve();
          await failed.promise;
          throw new Error("save failed");
        },
        mountListeners: ({ reset }) => {
          listenerReset = reset;
          return () => {};
        },
      });
      const { result, rerender } = await renderHookSuspended(
        ({ key }: { key: string }) => useForm({ query: { key } }),
        { wrapper: Wrapper, initialProps: { key: "1" } },
      );
      act(() => result.current.form.set(path.name, "Edited Name"));
      let saving!: Promise<boolean>;
      act(() => {
        saving = result.current.saveAsync();
      });
      await act(async () => await entered.promise);
      await act(async () => {
        rerender({ key: "2" });
      });
      failed.resolve();
      await act(async () => expect(await saving).toBe(false));
      const remote = { key: "2", name: "Remote Name", age: 30 };
      act(() => listenerReset(remote));
      expect(result.current.form.value()).toEqual(remote);
    });
  });
});
