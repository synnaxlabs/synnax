// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, scheduler, sleep, TimeSpan } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import {
  Component,
  type FC,
  Fragment,
  type PropsWithChildren,
  type ReactNode,
  StrictMode,
  Suspense,
  useEffect,
  useRef,
} from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";

export const exampleProps = z.object({
  x: z.number(),
});

class ExampleLeaf extends aether.Leaf<typeof exampleProps> {
  static readonly TYPE = "ExampleLeaf";
  updatef = vi.fn();
  deletef = vi.fn();

  override schema = exampleProps;

  override afterUpdate(): void {
    this.updatef();
  }

  override afterDelete(): void {
    this.deletef();
  }
}

class ExampleComposite extends aether.Composite<typeof exampleProps, ExampleLeaf> {
  updatef = vi.fn();
  deletef = vi.fn();

  static readonly TYPE = "ExampleComposite";

  override schema = exampleProps;

  override afterUpdate(): void {
    this.updatef();
  }

  override afterDelete(): void {
    this.deletef();
  }
}

const invokeMethodsSchema = {
  fireAndForget: z.function({ output: z.void() }),
  getValue: z.function({ output: z.number() }),
  throwError: z.function({ output: z.number() }),
  neverResponds: z.function({ output: z.number() }),
  updateState: z.function({ input: z.tuple([z.number()]), output: z.void() }),
  echo: z.function({
    input: z.tuple([z.number(), z.string()]),
    output: z.tuple([z.number(), z.string()]),
  }),
  slowEcho: z.function({ input: z.tuple([z.number()]), output: z.number() }),
} satisfies aether.MethodsSchema;

class InvokeLeaf
  extends aether.Leaf<typeof exampleProps, {}, typeof invokeMethodsSchema>
  implements aether.HandlersFromSchema<typeof invokeMethodsSchema>
{
  static readonly TYPE = "InvokeLeaf";
  override schema = exampleProps;
  override methods = invokeMethodsSchema;
  fireAndForgetSpy = vi.fn();
  getValueSpy = vi.fn(() => 42);
  throwErrorSpy = vi.fn(() => {
    throw new Error("Test error");
  });
  neverRespondsSpy = vi.fn(() => new Promise<number>(() => {}));
  fireAndForget(): void {
    this.fireAndForgetSpy();
  }
  getValue(): number {
    return this.getValueSpy();
  }
  throwError(): number {
    return this.throwErrorSpy();
  }
  neverResponds(): Promise<number> {
    return this.neverRespondsSpy();
  }
  updateState(x: number): void {
    this.setState({ x });
  }
  echoSpy = vi.fn((n: number, s: string): [number, string] => [n, s]);
  echo(n: number, s: string): [number, string] {
    return this.echoSpy(n, s);
  }
  slowEchoResolvers: Array<() => void> = [];
  async slowEcho(n: number): Promise<number> {
    return await new Promise<number>((resolve) => {
      this.slowEchoResolvers.push(() => resolve(n));
    });
  }
  override afterUpdate(): void {}
  override afterDelete(): void {}
}

const multiProps = z.object({
  x: z.number(),
  y: z.string(),
});

class MultiLeaf extends aether.Leaf<typeof multiProps> {
  static readonly TYPE = "MultiLeaf";
  override schema = multiProps;
  override afterUpdate(): void {}
  override afterDelete(): void {}
}

class EchoOnUpdateLeaf extends aether.Leaf<typeof exampleProps> {
  static readonly TYPE = "EchoOnUpdateLeaf";
  override schema = exampleProps;
  private echoed = false;
  override afterUpdate(): void {
    if (this.echoed) return;
    this.echoed = true;
    // Defer the push so it lands outside the synchronous mock-worker round- trip — the
    // property the pre-mount state-update path needs to test. A real Worker.postMessage
    // delivers on a macrotask; queueMicrotask is a microtask, but either satisfies
    // "outside the current render" which is what this fixture exists to exercise.
    queueMicrotask(() => this.setState({ x: this.state.x + 1 }));
  }
  override afterDelete(): void {}
}

class ErrorOnUpdateLeaf extends aether.Leaf<typeof exampleProps> {
  static readonly TYPE = "ErrorOnUpdateLeaf";
  override schema = exampleProps;
  override afterUpdate(): void {
    throw new Error("ErrorOnUpdateLeaf afterUpdate failure");
  }
  override afterDelete(): void {}
}

const REGISTRY: aether.ComponentRegistry = {
  [ExampleLeaf.TYPE]: ExampleLeaf,
  [ExampleComposite.TYPE]: ExampleComposite,
  [InvokeLeaf.TYPE]: InvokeLeaf,
  [MultiLeaf.TYPE]: MultiLeaf,
  [EchoOnUpdateLeaf.TYPE]: EchoOnUpdateLeaf,
  [ErrorOnUpdateLeaf.TYPE]: ErrorOnUpdateLeaf,
};

type TestProviderProps = PropsWithChildren<
  Partial<Omit<Aether.ProviderProps, "worker">>
>;

const newProvider = async (): Promise<[FC<TestProviderProps>, aether.Root]> => {
  const [workerSide, mainSide] = aether.createMockPair();
  const root = aether.render({ worker: workerSide, registry: REGISTRY });
  return [
    (props: TestProviderProps) => (
      <Aether.Provider worker={mainSide} strictWriters {...props} />
    ),
    root,
  ];
};

/** Comms that hold each direction's messages until the spec delivers them, so a main
 * update and a worker push can cross in flight. */
const createHeldPair = () => {
  const toWorker: aether.MainMessage[][] = [];
  const toMain: aether.WorkerMessage[][] = [];
  let workerHandler: (messages: aether.MainMessage[]) => void = () => {};
  let mainHandler: (messages: aether.WorkerMessage[]) => void = () => {};
  const flushed = async (): Promise<void> => await scheduler.nextTask();
  return {
    workerSide: {
      send: (messages) => toMain.push(messages),
      handle: (handler) => (workerHandler = handler),
    } satisfies aether.WorkerComms,
    mainSide: {
      send: (messages) => toWorker.push(messages),
      handle: (handler) => (mainHandler = handler),
    } satisfies aether.MainComms,
    toWorker,
    deliverToWorker: async (): Promise<void> => {
      await flushed();
      for (const messages of toWorker.splice(0)) workerHandler(messages);
    },
    deliverToMain: async (): Promise<void> => {
      await flushed();
      for (const messages of toMain.splice(0)) mainHandler(messages);
    },
  };
};

class FakeWorker {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: ((e: ErrorEvent) => void) | null = null;
  onmessageerror: ((e: MessageEvent) => void) | null = null;
  postMessage = vi.fn();
  terminate = vi.fn();
  constructor(public url: string | URL) {}
}

interface CapturedError {
  current: Error | null;
}

class ErrorBoundary extends Component<
  PropsWithChildren<{ captured: CapturedError; fallback?: ReactNode }>,
  { hasError: boolean }
> {
  override state = { hasError: false };
  static getDerivedStateFromError() {
    return { hasError: true };
  }
  override componentDidCatch(error: Error): void {
    this.props.captured.current = error;
  }
  override render(): ReactNode {
    if (this.state.hasError) return this.props.fallback ?? null;
    return this.props.children;
  }
}

/** A leaf that only registers itself with the initial state `{ x: 0 }`. */
const MinimalLeaf = (): null => {
  Aether.use({ type: ExampleLeaf.TYPE, schema: exampleProps, initialState: { x: 0 } });
  return null;
};

interface RenderInvokeOptions extends Omit<TestProviderProps, "children"> {
  /** The invoke timeout of the component, not of the provider. */
  componentTimeout?: TimeSpan;
  /** Calls during the first render, while the handle is staged and not attached. */
  duringRender?: boolean;
}

/** Renders one InvokeLeaf whose component passes its methods to call once. */
const renderInvoke = async (
  call: (methods: aether.CallersFromSchema<typeof invokeMethodsSchema>) => void,
  { componentTimeout, duringRender = false, ...props }: RenderInvokeOptions = {},
) => {
  const [Provider, root] = await newProvider();
  const C = () => {
    const [, , , methods] = Aether.use({
      type: InvokeLeaf.TYPE,
      schema: exampleProps,
      initialState: { x: 0 },
      methods: invokeMethodsSchema,
      invokeTimeout: componentTimeout,
    });
    const called = useRef(false);
    if (duringRender && !called.current) {
      called.current = true;
      call(methods);
    }
    useEffect(() => {
      if (!duringRender) call(methods);
    }, [methods]);
    return null;
  };
  const utils = render(
    <Provider {...props}>
      <C />
    </Provider>,
  );
  await waitFor(() => expect(root.children.length).toBe(1));
  return { ...utils, leaf: root.children[0] as InvokeLeaf };
};

const DURING_RENDER: RenderInvokeOptions = { duringRender: true };

/** Renders a component three times and expects the hook to return one value. */
const expectStableAcrossRerenders = async (useValue: () => unknown): Promise<void> => {
  const [Provider, root] = await newProvider();
  const captured: unknown[] = [];
  const C = ({ trigger }: { trigger: number }) => {
    captured.push(useValue());
    return <span>{trigger}</span>;
  };
  const { rerender } = render(
    <Provider>
      <C trigger={1} />
    </Provider>,
  );
  await waitFor(() => expect(root.children.length).toBe(1));
  for (const trigger of [2, 3])
    rerender(
      <Provider>
        <C trigger={trigger} />
      </Provider>,
    );
  expect(captured.length).toBeGreaterThanOrEqual(3);
  for (let i = 1; i < captured.length; i++) expect(captured[i]).toBe(captured[0]);
};

describe("Aether Main", () => {
  describe("leaf", () => {
    it("should set the initial state correctly", async () => {
      const [Provider, root] = await newProvider();
      render(
        <Provider>
          <MinimalLeaf />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const first = root.children[0] as ExampleLeaf;
      expect(first.type).toBe(ExampleLeaf.TYPE);
      expect(first.state).toEqual({ x: 0 });
    });
    it("should update the state on a call to setState", async () => {
      const [Provider, root] = await newProvider();
      const ExampleLeafC = () => {
        const [, , setState] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        const set = useRef(false);
        if (!set.current) {
          setState({ x: 1 });
          set.current = true;
        }
        return null;
      };
      render(
        <Provider>
          <ExampleLeafC />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const first = root.children[0] as ExampleLeaf;
      expect(first.type).toBe(ExampleLeaf.TYPE);
      expect(first.state).toEqual({ x: 1 });
    });
    it("should trigger afterDelete on unmount", async () => {
      const [Provider, root] = await newProvider();
      const { unmount } = render(
        <Provider>
          <MinimalLeaf />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      expect(leaf.deletef).not.toHaveBeenCalled();
      unmount();
      await waitFor(() => expect(leaf.deletef).toHaveBeenCalled());
    });
  });
  describe("invoke", () => {
    it("should invoke fire-and-forget method on worker", async () => {
      const { leaf } = await renderInvoke((methods) => {
        methods.fireAndForget();
      }, DURING_RENDER);
      await waitFor(() => expect(leaf.fireAndForgetSpy).toHaveBeenCalled());
    });
    it("should resolve async invoke with worker return value", async () => {
      let result: number | null = null;
      await renderInvoke((methods) => {
        void methods.getValue().then((v) => {
          result = v;
        });
      }, DURING_RENDER);
      await waitFor(() => expect(result).not.toBeNull());
      expect(result).toBe(42);
    });
    it("should reject async invoke when worker method throws", async () => {
      const captured: { error: Error | null } = { error: null };
      await renderInvoke((methods) => {
        void methods.throwError().catch((e: unknown) => {
          captured.error = errors.fromUnknown(e);
        });
      }, DURING_RENDER);
      await waitFor(() => expect(captured.error).not.toBeNull());
      expect(captured.error?.message).toContain("Test error");
    });
    it("should reject async invoke on timeout", async () => {
      const captured: { error: Error | null } = { error: null };
      await renderInvoke(
        (methods) => {
          void methods.neverResponds().catch((e: unknown) => {
            captured.error = errors.fromUnknown(e);
          });
        },
        { ...DURING_RENDER, invokeTimeout: TimeSpan.milliseconds(250) },
      );
      expect(captured.error).toBeNull();
      await waitFor(() => expect(captured.error).not.toBeNull());
      expect(captured.error?.name).toBe("TimeoutError");
    });
    it("should prefer the invoke timeout of the component", async () => {
      const captured: { error: Error | null } = { error: null };
      await renderInvoke(
        (methods) => {
          void methods.neverResponds().catch((e: unknown) => {
            captured.error = errors.fromUnknown(e);
          });
        },
        {
          ...DURING_RENDER,
          componentTimeout: TimeSpan.milliseconds(50),
          invokeTimeout: TimeSpan.seconds(60),
        },
      );
      await waitFor(() => expect(captured.error).not.toBeNull());
      expect(captured.error?.name).toBe("TimeoutError");
    });
    it("should abort pending invoke on component unmount", async () => {
      const captured: { error: Error | null } = { error: null };
      const { unmount } = await renderInvoke((methods) => {
        void methods.neverResponds().catch((e: unknown) => {
          captured.error = errors.fromUnknown(e);
        });
      }, DURING_RENDER);
      expect(captured.error).toBeNull();
      unmount();
      await waitFor(() => expect(captured.error).not.toBeNull());
      expect(captured.error?.message).toBe("Component deleted");
    });
    it("should not resolve an invoke with the late answer of a replaced component", async () => {
      const [Provider, root] = await newProvider();
      const results = new Map<number, number>();
      const failures = new Map<number, string>();
      const C = ({ n }: { n: number }) => {
        const [, , , methods] = Aether.use({
          aetherKey: "same",
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        useEffect(() => {
          void methods
            .slowEcho(n)
            .then((r) => results.set(n, r))
            .catch((e: unknown) => failures.set(n, errors.fromUnknown(e).message));
        }, []);
        return null;
      };
      const leaf = (): InvokeLeaf | undefined => root.children[0] as InvokeLeaf;
      const { rerender } = render(
        <Provider>
          <C key="a" n={1} />
        </Provider>,
      );
      await waitFor(() => expect(leaf()?.slowEchoResolvers).toHaveLength(1));
      const first = leaf()!;
      rerender(
        <Provider>
          <C key="b" n={2} />
        </Provider>,
      );
      await waitFor(() => {
        expect(leaf()).not.toBe(first);
        expect(leaf()?.slowEchoResolvers).toHaveLength(1);
      });
      first.slowEchoResolvers[0]();
      leaf()!.slowEchoResolvers[0]();
      await waitFor(() => expect(results.has(2)).toBe(true));
      expect(results.get(2)).toBe(2);
      expect(failures.get(1)).toBe("Component deleted");
      expect(failures.has(2)).toBe(false);
    });

    it("should forward multiple positional args spread to the worker handler", async () => {
      const captured: { result: [number, string] | null } = { result: null };
      const { leaf } = await renderInvoke((methods) => {
        void methods.echo(7, "hello").then((r) => {
          captured.result = r;
        });
      });
      await waitFor(() => expect(leaf.echoSpy).toHaveBeenCalled());
      expect(leaf.echoSpy.mock.calls[0]).toEqual([7, "hello"]);
      await waitFor(() => expect(captured.result).not.toBeNull());
      expect(captured.result).toEqual([7, "hello"]);
    });
    it("should resolve multiple concurrent invokes to their own callers", async () => {
      const results: number[] = [];
      const { leaf } = await renderInvoke((methods) => {
        void methods.slowEcho(1).then((r) => results.push(r));
        void methods.slowEcho(2).then((r) => results.push(r));
        void methods.slowEcho(3).then((r) => results.push(r));
      });
      await waitFor(() => expect(leaf.slowEchoResolvers.length).toBe(3));
      // Resolve out of order to confirm correlation, not ordering, matters.
      leaf.slowEchoResolvers[2]();
      leaf.slowEchoResolvers[0]();
      leaf.slowEchoResolvers[1]();
      await waitFor(() => expect(results.length).toBe(3));
      expect(results.sort()).toEqual([1, 2, 3]);
    });
    it("should invoke fire-and-forget methods in submission order", async () => {
      const { leaf } = await renderInvoke((methods) => {
        methods.fireAndForget();
        methods.fireAndForget();
        methods.fireAndForget();
      });
      await waitFor(() => expect(leaf.fireAndForgetSpy).toHaveBeenCalledTimes(3));
    });
  });
  describe("use", () => {
    it("should call onAetherChange when worker updates state", async () => {
      const [Provider, root] = await newProvider();
      const onAetherChange = vi.fn();
      const InvokeLeafC = () => {
        const [, , , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
          onAetherChange,
        });
        const called = useRef(false);
        if (!called.current) {
          called.current = true;
          methods.updateState(99);
        }
        return null;
      };
      render(
        <Provider>
          <InvokeLeafC />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      await waitFor(() => expect(onAetherChange).toHaveBeenCalled());
      expect(onAetherChange).toHaveBeenCalledWith({ x: 99 });
    });
    it("should pass current state to functional setState", async () => {
      const [Provider, root] = await newProvider();
      const ExampleLeafC = () => {
        const [, state, setState] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 10 },
        });
        const called = useRef(false);
        if (!called.current && state.x === 10) {
          called.current = true;
          setState((prev) => ({ x: prev.x + 5 }));
        }
        return null;
      };
      render(
        <Provider>
          <ExampleLeafC />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      await waitFor(() => expect(leaf.state.x).toBe(15));
    });
    it("should propagate worker-pushed state to the main thread state", async () => {
      const [Provider] = await newProvider();
      const observed: { x: number | null } = { x: null };
      const C = () => {
        const [, state, , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        observed.x = state.x;
        const called = useRef(false);
        if (!called.current) {
          called.current = true;
          methods.updateState(42);
        }
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(observed.x).toBe(42));
    });
    it("should propagate multiple sequential worker pushes in order", async () => {
      const [Provider] = await newProvider();
      const observed: { x: number | null } = { x: null };
      const C = () => {
        const [, state, , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        observed.x = state.x;
        const called = useRef(false);
        if (!called.current) {
          called.current = true;
          methods.updateState(1);
          methods.updateState(2);
          methods.updateState(3);
        }
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(observed.x).toBe(3));
    });
    it("should keep setState identity stable across re-renders", async () => {
      await expectStableAcrossRerenders(() => {
        const [, , setState] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return setState;
      });
    });
    it("should keep path identity stable across re-renders", async () => {
      await expectStableAcrossRerenders(() => {
        const [{ path }] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return path;
      });
    });
    it("should keep methods identity stable when methodsSchema reference is stable", async () => {
      await expectStableAcrossRerenders(() => {
        const [, , , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        return methods;
      });
    });
    it("should ignore changes to initialState after the first render", async () => {
      const [Provider, root] = await newProvider();
      const C = ({ x }: { x: number }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x },
        });
        return null;
      };
      const { rerender } = render(
        <Provider>
          <C x={1} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      expect(leaf.state.x).toBe(1);
      rerender(
        <Provider>
          <C x={99} />
        </Provider>,
      );
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(leaf.state.x).toBe(1);
    });
    it("should ignore type prop changes after the first render", async () => {
      // The `type` prop is component identity, not a normal prop: it is read once at
      // register time and ignored on subsequent renders. Consumers pass module-level
      // constants here in all real usage; changing it would mean "I want a different
      // worker component", which is what unmount + remount is for.
      const [Provider, root] = await newProvider();
      const C = ({ type }: { type: string }) => {
        Aether.use({
          type,
          schema: exampleProps,
          initialState: { x: 7 },
          aetherKey: "stable-key",
        });
        return null;
      };
      const { rerender } = render(
        <Provider>
          <C type={ExampleLeaf.TYPE} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const original = root.children[0] as ExampleLeaf;
      expect(original.type).toBe(ExampleLeaf.TYPE);
      rerender(
        <Provider>
          <C type={InvokeLeaf.TYPE} />
        </Provider>,
      );
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(root.children.length).toBe(1);
      expect(root.children[0]).toBe(original);
      expect(original.deletef).not.toHaveBeenCalled();
      expect(original.type).toBe(ExampleLeaf.TYPE);
    });
    it("should ignore aetherKey changes after the first render", async () => {
      const [Provider, root] = await newProvider();
      const C = ({ k }: { k: string }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: k,
        });
        return null;
      };
      const { rerender } = render(
        <Provider>
          <C k="first" />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const original = root.children[0] as ExampleLeaf;
      expect(original.key).toBe("first");
      rerender(
        <Provider>
          <C k="second" />
        </Provider>,
      );
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(root.children.length).toBe(1);
      expect(root.children[0]).toBe(original);
      expect(original.key).toBe("first");
    });
    it("should throw when initialState fails schema validation", async () => {
      const [Provider] = await newProvider();
      const captured: CapturedError = { current: null };
      const C = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          // @ts-expect-error — intentionally invalid for the test
          initialState: { x: "not a number" },
        });
        return null;
      };
      const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
      render(
        <ErrorBoundary captured={captured}>
          <Provider>
            <C />
          </Provider>
        </ErrorBoundary>,
      );
      await waitFor(() => expect(captured.current).not.toBeNull());
      expect(captured.current?.message).toMatch(/number/i);
      errorSpy.mockRestore();
    });
    it("should throw when setState is called with state that fails schema validation", async () => {
      const [Provider, root] = await newProvider();
      const captured: { error: Error | null } = { error: null };
      const C = () => {
        const [, , setState] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        const called = useRef(false);
        if (!called.current) {
          called.current = true;
          try {
            // @ts-expect-error — intentionally invalid for the test
            setState({ x: "not a number" });
          } catch (e) {
            captured.error = e as Error;
          }
        }
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      await waitFor(() => expect(captured.error).not.toBeNull());
      expect(captured.error?.message).toMatch(/number/i);
    });
    it("should remain functional under StrictMode", async () => {
      const [Provider, root] = await newProvider();
      let observedX: number | null = null;
      const C = () => {
        const [, state, , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        observedX = state.x;
        useEffect(() => {
          methods.updateState(55);
        }, [methods]);
        return null;
      };
      render(
        <StrictMode>
          <Provider>
            <C />
          </Provider>
        </StrictMode>,
      );
      await waitFor(() => expect(observedX).toBe(55));
      await waitFor(() => expect(root.children.length).toBe(1));
      expect((root.children[0] as InvokeLeaf).state.x).toBe(55);
    });
  });
  describe("useUnidirectional", () => {
    const UnidirectionalLeaf = ({ x }: { x: number }) => {
      Aether.useUnidirectional({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        state: { x },
      });
      return null;
    };
    it("should update worker when state prop changes", async () => {
      const [Provider, root] = await newProvider();
      const { rerender } = render(
        <Provider>
          <UnidirectionalLeaf x={1} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      expect(leaf.state.x).toBe(1);
      rerender(
        <Provider>
          <UnidirectionalLeaf x={42} />
        </Provider>,
      );
      await waitFor(() => expect(leaf.state.x).toBe(42));
    });
    it("should not re-send when state is deeply equal", async () => {
      const [Provider, root] = await newProvider();
      const { rerender } = render(
        <Provider>
          <UnidirectionalLeaf x={5} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      await waitFor(() => expect(leaf.updatef).toHaveBeenCalled());
      const initialCount = leaf.updatef.mock.calls.length;
      rerender(
        <Provider>
          <UnidirectionalLeaf x={5} />
        </Provider>,
      );
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(leaf.updatef.mock.calls.length).toBe(initialCount);
    });
    it("should send the state prop as the initial worker state on first render", async () => {
      const [Provider, root] = await newProvider();
      render(
        <Provider>
          <UnidirectionalLeaf x={123} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      expect((root.children[0] as ExampleLeaf).state).toEqual({ x: 123 });
    });
    it("should support method invocation through methods", async () => {
      const [Provider, root] = await newProvider();
      const captured: { methods: unknown } = { methods: null };
      const C = () => {
        const { methods } = Aether.useUnidirectional({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          state: { x: 0 },
          methods: invokeMethodsSchema,
        });
        captured.methods = methods;
        useEffect(() => {
          methods.fireAndForget();
        }, [methods]);
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as InvokeLeaf;
      await waitFor(() => expect(leaf.fireAndForgetSpy).toHaveBeenCalled());
    });
    it("should return a path that ends with the component's generated key", async () => {
      const [Provider, root] = await newProvider();
      const captured: { path: readonly string[] | null } = { path: null };
      const C = () => {
        const { path } = Aether.useUnidirectional({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          state: { x: 0 },
          aetherKey: "uni-key",
        });
        captured.path = path;
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      expect(captured.path).toEqual(["root", "uni-key"]);
      expect((root.children[0] as ExampleLeaf).key).toBe("uni-key");
    });
    it("should propagate rapid state-prop changes to the worker", async () => {
      const [Provider, root] = await newProvider();
      const { rerender } = render(
        <Provider>
          <UnidirectionalLeaf x={0} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      for (let i = 1; i <= 5; i++)
        rerender(
          <Provider>
            <UnidirectionalLeaf x={i} />
          </Provider>,
        );
      await waitFor(() => expect(leaf.state.x).toBe(5));
    });
    it("should not internally re-render the consumer between prop changes", async () => {
      const [Provider, root] = await newProvider();
      let renderCount = 0;
      const C = ({ x }: { x: number }) => {
        renderCount++;
        Aether.useUnidirectional({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          state: { x },
        });
        return null;
      };
      render(
        <Provider>
          <C x={1} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      await sleep.sleep(TimeSpan.milliseconds(75));
      const baseline = renderCount;
      await sleep.sleep(TimeSpan.milliseconds(75));
      expect(renderCount).toBe(baseline);
    });
  });
  describe("useControlled", () => {
    const stateZ = z.object({
      x: z.number(),
      label: z.string().optional(),
      doubled: z.number().default(0),
      count: z.number().default(0),
    });
    class ReportLeaf extends aether.Leaf<typeof stateZ> {
      static readonly TYPE = "ReportLeaf";
      override schema = stateZ;
      updates = vi.fn();
      override afterUpdate(): void {
        this.updates();
      }
      override afterDelete(): void {}
      report(next: Partial<z.infer<typeof stateZ>>): void {
        this.setState((p) => ({ ...p, ...next }));
      }
    }
    const mount = async () => {
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({
        worker: workerSide,
        registry: { [ReportLeaf.TYPE]: ReportLeaf },
      });
      const rendered: number[] = [];
      const Double = (props: { x: number; label?: string }) => {
        const { reported } = Aether.useControlled({
          type: ReportLeaf.TYPE,
          schema: stateZ,
          props,
          select: ({ doubled }) => ({ doubled }),
        });
        rendered.push(reported.doubled);
        return null;
      };
      const draw = (x: number, label?: string) => (
        <Aether.Provider worker={mainSide}>
          <Double x={x} {...(label != null && { label })} />
        </Aether.Provider>
      );
      const { rerender } = render(draw(1, "a"));
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ReportLeaf;
      await scheduler.nextTask();
      const set = async (x: number, label?: string): Promise<void> => {
        rerender(draw(x, label));
        await act(scheduler.nextTask);
      };
      const report = async (...args: Parameters<ReportLeaf["report"]>) => {
        leaf.report(...args);
        await act(scheduler.nextTask);
      };
      return { leaf, rendered, set, report };
    };

    it("should render once and update the worker once on mount", async () => {
      const { leaf, rendered } = await mount();
      expect(rendered).toEqual([0]);
      expect(leaf.updates).toHaveBeenCalledTimes(1);
      expect(leaf.state).toEqual({ x: 1, label: "a", doubled: 0, count: 0 });
    });

    it("should push changed props, and keep what the worker reported", async () => {
      const { leaf, rendered, set, report } = await mount();
      await report({ doubled: 2 });
      await set(5);
      expect(leaf.state).toEqual({ x: 5, doubled: 2, count: 0 });
      expect(rendered).toEqual([0, 2, 2]);
    });

    it("should clear a prop that the caller leaves out", async () => {
      const { leaf, set } = await mount();
      await set(1);
      expect(leaf.state.label).toBeUndefined();
    });

    it("should push nothing on a render with equal props", async () => {
      const { leaf, set, report } = await mount();
      // Only a change of the worker shows a push of props that it already has.
      await report({ x: 9 });
      leaf.updates.mockClear();
      await set(1, "a");
      expect(leaf.updates).not.toHaveBeenCalled();
      expect(leaf.state.x).toEqual(9);
    });

    it("should render again only when what it selects changes", async () => {
      const { rendered, report } = await mount();
      await report({ count: 1 });
      expect(rendered).toEqual([0]);
      await report({ doubled: 2, count: 2 });
      expect(rendered).toEqual([0, 2]);
    });
  });

  describe("useLifecycle", () => {
    it("should trigger delete on unmount", async () => {
      const [Provider, root] = await newProvider();
      const LifecycleLeaf = () => {
        Aether.useLifecycle({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return null;
      };
      const { unmount } = render(
        <Provider>
          <LifecycleLeaf />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      expect(leaf.deletef).not.toHaveBeenCalled();
      unmount();
      await waitFor(() => expect(leaf.deletef).toHaveBeenCalled());
    });
    it("should send the initialState as the worker's first state", async () => {
      const [Provider, root] = await newProvider();
      const C = () => {
        Aether.useLifecycle({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 77 },
        });
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      expect((root.children[0] as ExampleLeaf).state).toEqual({ x: 77 });
    });
    it("should expose a setState that updates the worker", async () => {
      const [Provider, root] = await newProvider();
      const captured: { setState: ((s: { x: number }) => void) | null } = {
        setState: null,
      };
      const C = () => {
        const { setState } = Aether.useLifecycle({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        captured.setState = setState;
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      captured.setState?.({ x: 31 });
      await waitFor(() => expect((root.children[0] as ExampleLeaf).state.x).toBe(31));
    });
    it("should expose methods bound to the worker component", async () => {
      const [Provider, root] = await newProvider();
      const captured: { methods: ReturnType<typeof Aether.useLifecycle> | null } = {
        methods: null,
      };
      const C = () => {
        const handle = Aether.useLifecycle({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        captured.methods = handle;
        useEffect(() => {
          handle.methods.updateState(82);
        }, [handle.methods]);
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      await waitFor(() => expect((root.children[0] as InvokeLeaf).state.x).toBe(82));
    });
    it("should return a path of [...parentPath, generatedKey]", async () => {
      const [Provider, root] = await newProvider();
      const captured: { path: readonly string[] | null } = { path: null };
      const C = () => {
        const { path } = Aether.useLifecycle({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "lifecycle-key",
        });
        captured.path = path;
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      expect(captured.path).toEqual(["root", "lifecycle-key"]);
    });
    it("should not re-render the consumer on worker state pushes", async () => {
      const [Provider, root] = await newProvider();
      let renderCount = 0;
      const C = () => {
        renderCount++;
        const { methods } = Aether.useLifecycle({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        useEffect(() => {
          methods.updateState(11);
          methods.updateState(22);
          methods.updateState(33);
        }, [methods]);
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      await waitFor(() => expect((root.children[0] as InvokeLeaf).state.x).toBe(33));
      const settled = renderCount;
      await sleep.sleep(TimeSpan.milliseconds(75));
      expect(renderCount).toBe(settled);
    });
  });
  describe("Composite", () => {
    it("should nest children under parent path", async () => {
      const [Provider, root] = await newProvider();
      const Parent = () => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 1 },
        });
        return (
          <Aether.Composite path={path}>
            <Child />
          </Aether.Composite>
        );
      };
      const Child = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 2 },
        });
        return null;
      };
      render(
        <Provider>
          <Parent />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const composite = root.children[0] as ExampleComposite;
      expect(composite.type).toBe(ExampleComposite.TYPE);
      await waitFor(() => expect(composite.children.length).toBe(1));
      const leaf = composite.children[0] as ExampleLeaf;
      expect(leaf.type).toBe(ExampleLeaf.TYPE);
      expect(leaf.state.x).toBe(2);
    });
    it("should give two siblings under one Composite distinct paths", async () => {
      const [Provider, root] = await newProvider();
      const Parent = () => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return (
          <Aether.Composite path={path}>
            <Child aetherKey="a" x={1} />
            <Child aetherKey="b" x={2} />
          </Aether.Composite>
        );
      };
      const Child = ({ aetherKey, x }: { aetherKey: string; x: number }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x },
          aetherKey,
        });
        return null;
      };
      render(
        <Provider>
          <Parent />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const composite = root.children[0] as ExampleComposite;
      await waitFor(() => expect(composite.children.length).toBe(2));
      const keys = composite.children.map((c) => c.key).sort();
      expect(keys).toEqual(["a", "b"]);
      const byKey = Object.fromEntries(
        composite.children.map((c) => [c.key, c]),
      ) as Record<string, ExampleLeaf>;
      expect(byKey.a.state.x).toBe(1);
      expect(byKey.b.state.x).toBe(2);
    });
    it("should support arbitrarily deep Composite > Composite > Leaf nesting", async () => {
      const [Provider, root] = await newProvider();
      const Outer = () => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "outer",
        });
        return (
          <Aether.Composite path={path}>
            <Inner />
          </Aether.Composite>
        );
      };
      const Inner = () => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "inner",
        });
        return (
          <Aether.Composite path={path}>
            <Leaf />
          </Aether.Composite>
        );
      };
      const Leaf = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 9 },
          aetherKey: "leaf",
        });
        return null;
      };
      render(
        <Provider>
          <Outer />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const outer = root.children[0] as ExampleComposite;
      expect(outer.key).toBe("outer");
      await waitFor(() => expect(outer.children.length).toBe(1));
      const inner = outer.children[0] as ExampleComposite;
      expect(inner.key).toBe("inner");
      await waitFor(() => expect(inner.children.length).toBe(1));
      const leaf = inner.children[0] as ExampleLeaf;
      expect(leaf.key).toBe("leaf");
      expect(leaf.state.x).toBe(9);
    });
    it("should preserve child worker components across Composite re-renders", async () => {
      const [Provider, root] = await newProvider();
      const Parent = ({ trigger }: { trigger: number }) => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "parent",
        });
        return (
          <Aether.Composite path={path}>
            <Child trigger={trigger} />
          </Aether.Composite>
        );
      };
      const Child = ({ trigger }: { trigger: number }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "child",
        });
        return <span>{trigger}</span>;
      };
      const { rerender } = render(
        <Provider>
          <Parent trigger={1} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const composite = root.children[0] as ExampleComposite;
      await waitFor(() => expect(composite.children.length).toBe(1));
      const originalLeaf = composite.children[0] as ExampleLeaf;
      rerender(
        <Provider>
          <Parent trigger={2} />
        </Provider>,
      );
      rerender(
        <Provider>
          <Parent trigger={3} />
        </Provider>,
      );
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(composite.children.length).toBe(1);
      expect(composite.children[0]).toBe(originalLeaf);
      expect(originalLeaf.deletef).not.toHaveBeenCalled();
    });
    it("should keep a child's path reference stable across Composite re-renders", async () => {
      const [Provider, root] = await newProvider();
      const captured: unknown[] = [];
      const Parent = ({ trigger }: { trigger: number }) => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "parent-stable",
        });
        return (
          <Aether.Composite path={path}>
            <Child trigger={trigger} />
          </Aether.Composite>
        );
      };
      const Child = ({ trigger }: { trigger: number }) => {
        const [{ path }] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "child-stable",
        });
        captured.push(path);
        return <span>{trigger}</span>;
      };
      const { rerender } = render(
        <Provider>
          <Parent trigger={1} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      rerender(
        <Provider>
          <Parent trigger={2} />
        </Provider>,
      );
      rerender(
        <Provider>
          <Parent trigger={3} />
        </Provider>,
      );
      expect(captured.length).toBeGreaterThanOrEqual(3);
      for (let i = 1; i < captured.length; i++) expect(captured[i]).toBe(captured[0]);
    });
  });
  describe("Provider", () => {
    it("should surface worker-reported errors through the render tree", async () => {
      const [Provider] = await newProvider();
      const captured: CapturedError = { current: null };
      const C = () => {
        Aether.use({
          type: ErrorOnUpdateLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return null;
      };
      const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
      render(
        <ErrorBoundary captured={captured}>
          <Provider>
            <C />
          </Provider>
        </ErrorBoundary>,
      );
      await waitFor(() => expect(captured.current).not.toBeNull());
      expect(captured.current?.message).toMatch(
        /ErrorOnUpdateLeaf afterUpdate failure/,
      );
      errorSpy.mockRestore();
    });
    it("should render multiple independent children under one Provider", async () => {
      const [Provider, root] = await newProvider();
      const A = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 1 },
          aetherKey: "a",
        });
        return null;
      };
      const B = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 2 },
          aetherKey: "b",
        });
        return null;
      };
      render(
        <Provider>
          <A />
          <B />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(2));
      const byKey = Object.fromEntries(root.children.map((c) => [c.key, c])) as Record<
        string,
        ExampleLeaf
      >;
      expect(byKey.a.state.x).toBe(1);
      expect(byKey.b.state.x).toBe(2);
    });
    it("should clean up all child worker components on Provider unmount", async () => {
      const [Provider, root] = await newProvider();
      const A = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "cleanup-a",
        });
        return null;
      };
      const B = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "cleanup-b",
        });
        return null;
      };
      const { unmount } = render(
        <Provider>
          <A />
          <B />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(2));
      const leafA = root.children.find((c) => c.key === "cleanup-a") as ExampleLeaf;
      const leafB = root.children.find((c) => c.key === "cleanup-b") as ExampleLeaf;
      unmount();
      await waitFor(() => expect(leafA.deletef).toHaveBeenCalled());
      await waitFor(() => expect(leafB.deletef).toHaveBeenCalled());
    });
    it("should no-op when workerEnabled is false", async () => {
      const captured: CapturedError = { current: null };
      let renderedFine = false;
      const C = () => {
        const [, , setState] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        const did = useRef(false);
        if (!did.current) {
          did.current = true;
          setState({ x: 1 });
        }
        renderedFine = true;
        return null;
      };
      render(
        <ErrorBoundary captured={captured}>
          <Aether.Provider workerEnabled={false}>
            <C />
          </Aether.Provider>
        </ErrorBoundary>,
      );
      await waitFor(() => expect(renderedFine).toBe(true));
      expect(captured.current).toBeNull();
    });
    it("should throw when constructed without a worker source", () => {
      expect(() => new Aether.Store()).toThrow(/neither `worker` nor `workerURL`/);
    });
  });
  describe("worker transport errors", () => {
    let instances: FakeWorker[];
    beforeEach(() => {
      instances = [];
      class TrackedWorker extends FakeWorker {
        constructor(url: string | URL) {
          super(url);
          instances.push(this);
        }
      }
      vi.stubGlobal("Worker", TrackedWorker);
    });
    afterEach(() => {
      vi.unstubAllGlobals();
    });
    it("should surface worker.onerror events with location info", () => {
      const store = new Aether.Store({ workerURL: "test://worker" });
      store.connect();
      const listener = vi.fn();
      store.subscribeError(listener);
      expect(store.getError()).toBeNull();
      instances[0].onerror?.(
        new ErrorEvent("error", {
          message: "boom",
          filename: "worker.js",
          lineno: 42,
          colno: 7,
        }),
      );
      expect(listener).toHaveBeenCalledTimes(1);
      expect(store.getError()?.message).toBe(
        "[aether] worker error: boom (worker.js:42:7)",
      );
      store.dispose();
    });
    it("should fall back to 'unknown' when ErrorEvent carries no message", () => {
      const store = new Aether.Store({ workerURL: "test://worker" });
      store.connect();
      instances[0].onerror?.(new ErrorEvent("error"));
      expect(store.getError()?.message).toBe("[aether] worker error: unknown");
      store.dispose();
    });
    it("should surface worker.onmessageerror as a deserialization failure", () => {
      const store = new Aether.Store({ workerURL: "test://worker" });
      store.connect();
      const listener = vi.fn();
      store.subscribeError(listener);
      instances[0].onmessageerror?.(new MessageEvent("messageerror"));
      expect(listener).toHaveBeenCalledTimes(1);
      expect(store.getError()?.message).toBe(
        "[aether] failed to deserialize message from worker",
      );
      store.dispose();
    });
  });
  describe("crossing updates", () => {
    const stageLive = async () => {
      const pair = createHeldPair();
      const root = aether.render({
        worker: pair.workerSide,
        registry: { [MultiLeaf.TYPE]: MultiLeaf },
      });
      const store = new Aether.Store({ worker: pair.mainSide });
      const handle = store.stage({
        type: MultiLeaf.TYPE,
        schema: multiProps,
        path: ["root", "multi"],
        initialState: { x: 0, y: "a" },
      });
      handle.attach();
      await pair.deliverToWorker();
      await pair.deliverToMain();
      const leaf = root.children[0] as MultiLeaf;
      return { ...pair, handle, leaf };
    };

    it("should send only the fields a main update changed", async () => {
      const { handle, toWorker } = await stageLive();
      handle.setState((p) => ({ ...p, y: "b" }));
      await scheduler.nextTask();
      expect(toWorker.flat()).toEqual([
        {
          variant: "update",
          path: ["root", "multi"],
          type: MultiLeaf.TYPE,
          state: { y: "b" },
        },
      ]);
    });

    it("should keep a main update that a worker push crossed", async () => {
      const { handle, leaf, deliverToMain, deliverToWorker } = await stageLive();
      leaf.setState((p) => ({ ...p, x: 1 }));
      handle.setState((p) => ({ ...p, y: "b" }));
      await deliverToMain();
      expect(handle.getState()).toEqual({ x: 1, y: "b" });
      await deliverToWorker();
      expect(leaf.state).toEqual({ x: 1, y: "b" });
    });

    it("should keep a worker change that a main update crossed", async () => {
      const { handle, leaf, deliverToMain, deliverToWorker } = await stageLive();
      handle.setState((p) => ({ ...p, y: "b" }));
      leaf.setState((p) => ({ ...p, x: 1 }));
      await deliverToWorker();
      expect(leaf.state).toEqual({ x: 1, y: "b" });
      await deliverToMain();
      expect(handle.getState()).toEqual({ x: 1, y: "b" });
    });

    it("should do nothing for an update that changes no field", async () => {
      const { handle, toWorker } = await stageLive();
      const listener = vi.fn();
      handle.subscribe(listener);
      const before = handle.getState();
      handle.setState((p) => ({ ...p }));
      await scheduler.nextTask();
      expect(toWorker.flat()).toEqual([]);
      expect(listener).not.toHaveBeenCalled();
      expect(handle.getState()).toBe(before);
    });
  });

  describe("strictWriters", () => {
    // xBeforeAttach is set before the create flushes, so it rides on the create.
    const stageLive = async ({
      strictWriters = true,
      xBeforeAttach,
    }: { strictWriters?: boolean; xBeforeAttach?: number } = {}) => {
      const pair = createHeldPair();
      const root = aether.render({
        worker: pair.workerSide,
        registry: { [MultiLeaf.TYPE]: MultiLeaf },
      });
      const store = new Aether.Store({ worker: pair.mainSide, strictWriters });
      const handle = store.stage({
        type: MultiLeaf.TYPE,
        schema: multiProps,
        path: ["root", "multi"],
        initialState: { x: 0, y: "a" },
      });
      if (xBeforeAttach != null) handle.setState((p) => ({ ...p, x: xBeforeAttach }));
      handle.attach();
      await pair.deliverToWorker();
      await pair.deliverToMain();
      const leaf = root.children[0] as MultiLeaf;
      return { ...pair, store, handle, leaf };
    };

    const SHARED_X =
      "[aether.store] main and the worker both write x of MultiLeaf at root / multi. Give each top-level state field one writer.";

    it("should report a field that main changes after the worker changed it", async () => {
      const { store, handle, leaf, deliverToMain } = await stageLive();
      leaf.setState((p) => ({ ...p, x: 1 }));
      await deliverToMain();
      expect(store.getError()).toBeNull();
      handle.setState((p) => ({ ...p, x: 2 }));
      expect(store.getError()).toStrictEqual(new Error(SHARED_X));
    });

    it("should report a field that the worker changes after main changed it", async () => {
      const { store, handle, leaf, deliverToMain, deliverToWorker } = await stageLive();
      handle.setState((p) => ({ ...p, x: 1 }));
      await deliverToWorker();
      leaf.setState((p) => ({ ...p, x: 2 }));
      await deliverToMain();
      expect(store.getError()).toStrictEqual(new Error(SHARED_X));
    });

    it("should accept fields that each side writes alone", async () => {
      const { store, handle, leaf, deliverToMain, deliverToWorker } = await stageLive();
      handle.setState((p) => ({ ...p, y: "b" }));
      leaf.setState((p) => ({ ...p, x: 1 }));
      await deliverToWorker();
      await deliverToMain();
      handle.setState((p) => ({ ...p, y: "c" }));
      leaf.setState((p) => ({ ...p, x: 2 }));
      await deliverToWorker();
      await deliverToMain();
      expect(store.getError()).toBeNull();
      expect(handle.getState()).toEqual({ x: 2, y: "c" });
    });

    it("should not count the state that rides on the create", async () => {
      const { store, leaf, deliverToMain } = await stageLive({ xBeforeAttach: 5 });
      leaf.setState((p) => ({ ...p, x: 6 }));
      await deliverToMain();
      expect(store.getError()).toBeNull();
    });

    it("should report nothing when off", async () => {
      const { store, handle, leaf, deliverToMain } = await stageLive({
        strictWriters: false,
      });
      leaf.setState((p) => ({ ...p, x: 1 }));
      await deliverToMain();
      handle.setState((p) => ({ ...p, x: 2 }));
      expect(store.getError()).toBeNull();
    });

    it("should throw a shared field to the error boundary", async () => {
      const [Provider] = await newProvider();
      const captured: CapturedError = { current: null };
      // EchoOnUpdateLeaf pushes x + 1 once, after its first update.
      const C = () => {
        const [, { x }, setState] = Aether.use({
          type: EchoOnUpdateLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey: "echo",
        });
        useEffect(() => {
          if (x === 1) setState({ x: 5 });
        }, [x]);
        return null;
      };
      const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
      render(
        <ErrorBoundary captured={captured}>
          <Provider strictWriters>
            <C />
          </Provider>
        </ErrorBoundary>,
      );
      await waitFor(() => expect(captured.current).not.toBeNull());
      expect(captured.current).toStrictEqual(
        new Error(
          "[aether.store] main and the worker both write x of EchoOnUpdateLeaf at root / echo. Give each top-level state field one writer.",
        ),
      );
      errorSpy.mockRestore();
    });
  });

  describe("regression pins", () => {
    it("should silently collapse two siblings sharing an aetherKey to one worker entry (current behavior)", async () => {
      // Pin: today two components rendered under the same Provider with the same
      // aetherKey end up sharing a single worker entry; the second registration
      // overwrites the first's handler. The refactor may make this an error.
      const [Provider, root] = await newProvider();
      const C = ({ x }: { x: number }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x },
          aetherKey: "duplicate",
        });
        return null;
      };
      render(
        <Provider>
          <C x={1} />
          <C x={2} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      expect(leaf.key).toBe("duplicate");
      expect(leaf.state.x).toBe(2);
    });
    it("should never reach the worker for a handle that is staged but never attached", async () => {
      // A render React discards stages a handle and then drops it. Nothing may reach
      // the worker, because no delete message would ever name it.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({
        worker: workerSide,
        registry: { [ExampleLeaf.TYPE]: ExampleLeaf },
      });
      const store = new Aether.Store({ worker: mainSide });
      const handle = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: ["root", "discarded"],
        initialState: { x: 0 },
      });
      // Local state is readable even though the worker knows nothing.
      expect(handle.getState()).toEqual({ x: 0 });
      await waitFor(() => expect(root.children).toHaveLength(0));
      handle.setState({ x: 1 });
      await waitFor(() => expect(root.children).toHaveLength(0));
    });
    it("should not create worker components for renders discarded by suspense", async () => {
      // A suspending tree renders three times: the render that suspends, the retry,
      // and the render after the promise resolves. Only the last one commits. When
      // acquisition happened during render, all three reached the worker and the first
      // two were orphaned under keys no delete message would ever name.
      const [Provider, root] = await newProvider();
      let resolved = false;
      let release: () => void = () => {};
      const gate = new Promise<void>((resolve) => {
        release = () => {
          resolved = true;
          resolve();
        };
      });
      const Suspender = () => {
        // Throwing the promise rather than use()-ing it: the retry must land
        // synchronously for the assertion below to observe the discarded renders.
        // eslint-disable-next-line @typescript-eslint/only-throw-error
        if (!resolved) throw gate;
        return null;
      };
      render(
        <Provider>
          <Suspense fallback={null}>
            <MinimalLeaf />
            <MinimalLeaf />
            <MinimalLeaf />
            <Suspender />
          </Suspense>
        </Provider>,
      );
      expect(root.children).toHaveLength(0);
      release();
      await waitFor(() => expect(root.children).toHaveLength(3));
    });
    it("should drop invokes queued before a detach rather than replay them on re-attach", async () => {
      // An invoke issued before the create message flushes waits on the entry.
      // Detaching rejects its caller, so replaying it after a StrictMode re-attach
      // would run the side effect for a call the caller was already told had failed.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const handle = store.stage({
        type: InvokeLeaf.TYPE,
        schema: exampleProps,
        path: ["root", "invoker"],
        initialState: { x: 0 },
        methodsSchema: invokeMethodsSchema,
      });
      handle.attach();
      handle.methods.fireAndForget();
      handle.detach();
      handle.attach();
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as InvokeLeaf;
      expect(leaf.fireAndForgetSpy).not.toHaveBeenCalled();
    });
    it("should send one commit's worth of components as a single message", async () => {
      // postMessage's fixed cost dominates the payload at these sizes, so a mount must
      // cost one send rather than one per component.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const sends: aether.MainMessage[][] = [];
      const counted: aether.MainComms = {
        send: (values, transfer) => {
          sends.push(values);
          mainSide.send(values, transfer);
        },
        handle: (handler) => mainSide.handle(handler),
      };
      render(
        <Aether.Provider worker={counted}>
          <MinimalLeaf />
          <MinimalLeaf />
          <MinimalLeaf />
          <MinimalLeaf />
          <MinimalLeaf />
        </Aether.Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(5));
      expect(sends).toHaveLength(1);
      expect(sends[0]).toHaveLength(5);
    });
    it("should order a batch so every parent precedes its children", async () => {
      // Layout effects run children first, so the store sorts the batch by path depth.
      // The worker throws on a child whose parent it has never seen.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const sends: aether.MainMessage[][] = [];
      const counted: aether.MainComms = {
        send: (values, transfer) => {
          sends.push(values);
          mainSide.send(values, transfer);
        },
        handle: (handler) => mainSide.handle(handler),
      };
      const Nested = () => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return (
          <Aether.Composite path={path}>
            <MinimalLeaf />
          </Aether.Composite>
        );
      };
      render(
        <Aether.Provider worker={counted}>
          <Nested />
        </Aether.Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const depths = sends.flat().map((m) => ("path" in m ? m.path.length : 0));
      expect(depths).toEqual([...depths].sort((a, b) => a - b));
    });
    it("should hold a child's create until its parent attaches", async () => {
      // WebKit drains microtasks inside DOMParser, so a flush can run in the middle of
      // a commit: after a child's layout effect and before its parent's.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const parent = store.stage({
        type: ExampleComposite.TYPE,
        schema: exampleProps,
        path: ["root", "parent"],
        initialState: { x: 0 },
      });
      const child = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: [...parent.path, "child"],
        parent: parent.path,
        initialState: { x: 0 },
      });
      child.attach();
      await scheduler.nextMicrotask();
      expect(root.children).toHaveLength(0);
      parent.attach();
      await waitFor(() => expect(root.children).toHaveLength(1));
      const composite = root.children[0] as ExampleComposite;
      expect(composite.children).toHaveLength(1);
      expect(store.getError()).toBeNull();
    });
    it("should still send a child whose parent never attaches", async () => {
      // The worker is the one place that rejects an orphan, so a held create must reach
      // it once the task that attached it ends.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const parent = store.stage({
        type: ExampleComposite.TYPE,
        schema: exampleProps,
        path: ["root", "missing"],
        initialState: { x: 0 },
      });
      const orphan = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: [...parent.path, "orphan"],
        parent: parent.path,
        initialState: { x: 0 },
      });
      orphan.attach();
      await scheduler.nextMicrotask();
      expect(store.getError()).toBeNull();
      await waitFor(() =>
        expect(store.getError()?.message).toMatch(/missing does not exist/),
      );
      expect(root.children).toHaveLength(0);
    });
    it("should send a child at once when another component took its parent's path", async () => {
      // Siblings that share an aetherKey share one worker entry, so a child of the
      // displaced one goes out under its successor.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const displaced = store.stage({
        type: ExampleComposite.TYPE,
        schema: exampleProps,
        path: ["root", "shared"],
        initialState: { x: 0 },
      });
      const child = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: [...displaced.path, "child"],
        parent: displaced.path,
        initialState: { x: 0 },
      });
      const successor = store.stage({
        type: ExampleComposite.TYPE,
        schema: exampleProps,
        path: ["root", "shared"],
        initialState: { x: 0 },
      });
      child.attach();
      displaced.attach();
      successor.attach();
      await scheduler.nextMicrotask();
      expect(root.children).toHaveLength(1);
      const composite = root.children[0] as ExampleComposite;
      expect(composite.children).toHaveLength(1);
    });
    it("should send a child at once when this store did not stage its parent", async () => {
      // Pluto's spec harness builds its providers straight on the worker, so their
      // paths never pass through the store.
      const driver = aetherTest.createDriver(REGISTRY);
      driver.update(["root", "outside"], ExampleComposite.TYPE, { x: 0 });
      const store = new Aether.Store({ worker: driver.mainSide });
      const outside = ["root", "outside"];
      const child = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: [...outside, "child"],
        parent: outside,
        initialState: { x: 0 },
      });
      child.attach();
      await scheduler.nextMicrotask();
      const composite = driver.find<ExampleComposite>(outside);
      expect(composite.children).toHaveLength(1);
    });
    it("should deliver one tick of worker pushes as a single main-thread message", async () => {
      // Every delivery is one task on the main thread, so an unbatched push per
      // component is one React render per component.
      const [workerSide, mainSide] = aether.createMockPair();
      aether.render({ worker: workerSide, registry: REGISTRY });
      const deliveries: aether.WorkerMessage[][] = [];
      const counted: aether.MainComms = {
        send: (values, transfer) => mainSide.send(values, transfer),
        handle: (handler) =>
          mainSide.handle((values) => {
            deliveries.push(values);
            handler(values);
          }),
      };
      const setters = new Map<number, (x: number) => void>();
      const Leaf = ({ index }: { index: number }) => {
        const [, , , methods] = Aether.use({
          type: InvokeLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          methods: invokeMethodsSchema,
        });
        useEffect(() => {
          setters.set(index, methods.updateState);
        }, [index, methods]);
        return null;
      };
      render(
        <Aether.Provider worker={counted}>
          {[0, 1, 2, 3, 4].map((index) => (
            <Leaf key={index} index={index} />
          ))}
        </Aether.Provider>,
      );
      await waitFor(() => expect(setters.size).toBe(5));
      deliveries.length = 0;
      for (const [index, set] of setters) set(index + 1);
      await waitFor(() => expect(deliveries).toHaveLength(1));
      expect(deliveries[0]).toHaveLength(5);
    });
    it("should flush a component attached by a listener that a flush notified", async () => {
      // The store notifies subscribers while it drains creates. A component attached
      // from inside that notification arrives too late for the batch being sent, so the
      // store has to schedule another flush rather than strand it until an unrelated
      // send.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const stage = (key: string) =>
        store.stage({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          path: ["root", key],
          initialState: { x: 0 },
        });
      const first = stage("first");
      const second = stage("second");
      store.subscribe(["root", "first"], () => second.attach());
      first.attach();
      await waitFor(() => expect(root.children.length).toBe(2));
    });
    it("should stop treating entries as live once the store disposes", async () => {
      // dispose clears the worker tree but leaves the handles with their owners. An
      // entry still marked live would send an update for a path whose parent the worker
      // no longer has, which the tree rejects.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const parent = store.stage({
        type: ExampleComposite.TYPE,
        schema: exampleProps,
        path: ["root", "parent"],
        initialState: { x: 0 },
      });
      const child = store.stage({
        type: ExampleLeaf.TYPE,
        schema: exampleProps,
        path: ["root", "parent", "child"],
        initialState: { x: 0 },
      });
      parent.attach();
      child.attach();
      await waitFor(() => expect(root.children.length).toBe(1));
      store.dispose();
      expect(root.children).toHaveLength(0);
      child.setState({ x: 1 });
      await waitFor(() => expect(child.getState().x).toBe(1));
      expect(store.getError()).toBeNull();
      expect(root.children).toHaveLength(0);
    });
    it("should not spawn a worker until the provider commits", () => {
      // The Store is constructed during the Provider's render. Spawning the worker
      // there strands a live worker, and for synnax.Provider a live client, whenever
      // React discards that render.
      const instances: FakeWorker[] = [];
      class TrackedWorker extends FakeWorker {
        constructor(url: string | URL) {
          super(url);
          instances.push(this);
        }
      }
      vi.stubGlobal("Worker", TrackedWorker);
      const store = new Aether.Store({ workerURL: "test://worker" });
      expect(instances).toHaveLength(0);
      store.connect();
      expect(instances).toHaveLength(1);
      store.dispose();
      vi.unstubAllGlobals();
    });
    it("should keep leaves that share a key under different parents independent", async () => {
      // Two plots charting the same channel produce lines with identical keys. Identity
      // is the full path, not the leaf key, so neither plot evicts the other's line.
      const [Provider, root] = await newProvider();
      const Plot = ({ aetherKey, x }: { aetherKey: string; x: number }) => {
        const [{ path }] = Aether.use({
          type: ExampleComposite.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
          aetherKey,
        });
        return (
          <Aether.Composite path={path}>
            <Line x={x} />
          </Aether.Composite>
        );
      };
      const Line = ({ x }: { x: number }) => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x },
          aetherKey: "shared-line",
        });
        return null;
      };
      render(
        <Provider>
          <Plot aetherKey="plot-a" x={1} />
          <Plot aetherKey="plot-b" x={2} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(2));
      const byKey = Object.fromEntries(
        root.children.map((c) => [c.key, c as ExampleComposite]),
      );
      const plotA = byKey["plot-a"];
      const plotB = byKey["plot-b"];
      await waitFor(() => expect(plotA.children.length).toBe(1));
      await waitFor(() => expect(plotB.children.length).toBe(1));
      const lineA = plotA.children[0] as ExampleLeaf;
      const lineB = plotB.children[0] as ExampleLeaf;
      expect(lineA.key).toBe("shared-line");
      expect(lineB.key).toBe("shared-line");
      expect(lineA).not.toBe(lineB);
      expect(lineA.state.x).toBe(1);
      expect(lineB.state.x).toBe(2);
      // The worker pushes the new state to Line on the main thread.
      await act(async () => lineB.setState({ x: 99 }));
      expect(lineA.state.x).toBe(1);
      expect(lineB.state.x).toBe(99);
    });
    it("should create a fresh worker component when an aetherKey is reused after unmount", async () => {
      const [Provider, root] = await newProvider();
      const C = () => {
        Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 5 },
          aetherKey: "reused",
        });
        return null;
      };
      const first = render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const original = root.children[0] as ExampleLeaf;
      first.unmount();
      await waitFor(() => expect(original.deletef).toHaveBeenCalled());
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const fresh = root.children[0] as ExampleLeaf;
      expect(fresh).not.toBe(original);
      expect(fresh.state.x).toBe(5);
    });
    it("should apply worker state pushes that arrive during the mount window", async () => {
      // Pin: today, when the worker pushes state asynchronously in response to the
      // synchronous initial-state send, the consumer's rendered state eventually
      // reflects the push. The refactor should preserve this end-state behavior while
      // eliminating the React warnings that currently fire along the way (see the
      // warning pin below).
      const [Provider, root] = await newProvider();
      let observedX: number | null = null;
      const C = () => {
        const [, state] = Aether.use({
          type: EchoOnUpdateLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        observedX = state.x;
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => {
        expect(root.children.length).toBe(1);
        expect(observedX).toBe(1);
      });
      expect((root.children[0] as EchoOnUpdateLeaf).state.x).toBe(1);
    });
    it("should not fire the 'hasn't mounted yet' warning when worker pushes state during the mount window", async () => {
      const [Provider, root] = await newProvider();
      const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
      const C = () => {
        Aether.use({
          type: EchoOnUpdateLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 0 },
        });
        return null;
      };
      render(
        <Provider>
          <C />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as EchoOnUpdateLeaf;
      await waitFor(() => expect(leaf.state.x).toBe(1));
      const hasMountWarning = errorSpy.mock.calls.some(([msg]) => {
        const s =
          typeof msg === "string"
            ? msg
            : msg instanceof Error
              ? msg.message
              : String(msg);
        return /hasn't mounted yet/.test(s);
      });
      expect(hasMountWarning).toBe(false);
      errorSpy.mockRestore();
    });
    it("should keep handle state readable across a detach and re-attach", () => {
      // Pin: useSyncExternalStore may call getSnapshot for tearing detection while the
      // component is detached (StrictMode's cleanup-then-setup remount, which does not
      // re-render in between). The handle owns its state, so the read never gaps.
      const [workerSide, mainSide] = aether.createMockPair();
      const root = aether.render({ worker: workerSide, registry: REGISTRY });
      const store = new Aether.Store({ worker: mainSide });
      const path = ["root", "pinned"];
      const handle = store.stage({
        type: ExampleLeaf.TYPE,
        path,
        schema: exampleProps,
        initialState: { x: 7 },
      });
      expect(handle.getState()).toEqual({ x: 7 });
      handle.attach();
      expect(handle.getState()).toEqual({ x: 7 });
      handle.detach();
      expect(handle.getState()).toEqual({ x: 7 });
      handle.attach();
      expect(handle.getState()).toEqual({ x: 7 });
      expect(root.children).toHaveLength(0);
    });
    it("should survive re-parenting under the same aether path in a single commit", async () => {
      // Index-keyed rows re-parent surviving cells on row deletion: React mounts a
      // fresh instance (registering at the same path during render) before the old
      // instance's unmount cleanup runs, which must not clobber the new registration.
      const [Provider, root] = await newProvider();
      let observedX: number | null = null;
      const Cell = () => {
        const [, state] = Aether.use({
          type: ExampleLeaf.TYPE,
          schema: exampleProps,
          initialState: { x: 1 },
          aetherKey: "cell-b2",
        });
        observedX = state.x;
        return null;
      };
      const Rows = ({ rows }: { rows: string[][] }) => (
        <>
          {rows.map((cells, i) => (
            <Fragment key={i}>{cells.includes("b2") && <Cell />}</Fragment>
          ))}
        </>
      );
      const result = render(
        <Provider>
          <Rows rows={[["a1"], ["b2"]]} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      result.rerender(
        <Provider>
          <Rows rows={[["b2"]]} />
        </Provider>,
      );
      await waitFor(() => expect(root.children.length).toBe(1));
      const leaf = root.children[0] as ExampleLeaf;
      leaf.setState({ x: 42 });
      await waitFor(() => expect(observedX).toBe(42));
    });
  });
});
