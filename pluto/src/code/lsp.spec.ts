// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status, Synnax } from "@synnaxlabs/client";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { Code } from "@/code";

const { startMock, stopMock, optionsMock } = vi.hoisted(() => ({
  startMock: vi.fn(),
  stopMock: vi.fn(),
  optionsMock: vi.fn(),
}));

// The real language client pulls in monaco; replace it with a class whose start/stop
// are the only behaviors useLanguageServer drives. It records its options, which hold
// the middleware.
vi.mock("vscode-languageclient/browser", () => {
  class BaseLanguageClient {
    constructor(_: string, __: string, options: unknown) {
      optionsMock(options);
    }
    start = startMock;
    stop = stopMock;
  }
  return {
    BaseLanguageClient,
    CloseAction: { DoNotRestart: 1 },
    ErrorAction: { Continue: 1 },
  };
});

const CLIENT = {} as Synnax;

interface FakeURI {
  path: string;
  toString: () => string;
}

const parseURI = (raw: string): FakeURI => ({
  path: decodeURIComponent(new URL(raw).pathname),
  toString: () => raw,
});

// A Monaco with only the models that the language client reads and makes.
const createFakeMonaco = () => {
  const models = new Map<string, { value: string; language: string }>();
  const getModel = (uri: FakeURI) => {
    const key = uri.toString();
    const model = models.get(key);
    if (model == null) return null;
    return {
      getValue: () => model.value,
      setValue: (next: string) => void (model.value = next),
      dispose: () => void models.delete(key),
    };
  };
  const createModel = (value: string, language: string, uri: FakeURI) => {
    models.set(uri.toString(), { value, language });
    return getModel(uri);
  };
  return { models, Uri: { parse: parseURI }, editor: { getModel, createModel } };
};

type FakeMonaco = ReturnType<typeof createFakeMonaco>;

const asMonaco = (monaco: FakeMonaco): Code.UseLanguageServerParams["monaco"] =>
  monaco as unknown as Code.UseLanguageServerParams["monaco"];

const MONACO = asMonaco(createFakeMonaco());

// makeStream returns an LSPStream whose receive never settles, so a "connected" client
// stays connected until the hook aborts it.
const makeStream = (): Code.LSPStream & {
  closeSend: ReturnType<typeof vi.fn<() => void>>;
} => ({
  receive: () => new Promise<Code.LSPMessage>(() => {}),
  send: vi.fn(async () => {}),
  closeSend: vi.fn<() => void>(),
});

type StatusFn = (s: status.Status) => void;

describe("useLanguageServer", () => {
  let onStatus: ReturnType<typeof vi.fn<StatusFn>>;

  const statuses = (): status.Status[] => onStatus.mock.calls.map((c) => c[0]);
  const variants = (): string[] => statuses().map((s) => s.variant);
  const last = (): status.Status => statuses().at(-1) as status.Status;

  const renderLSP = (overrides: Partial<Code.UseLanguageServerParams> = {}) =>
    renderHook(() =>
      Code.useLanguageServer({
        monaco: MONACO,
        client: CLIENT,
        languageID: "arc",
        open: vi.fn().mockResolvedValue(makeStream()),
        onStatus,
        ...overrides,
      }),
    );

  // The first client start cold-loads the monaco runtime, whose deep CSS imports cannot
  // be evaluated under Node's ESM loader. That failure is a test-env artifact (CSS
  // loads fine in the browser), so absorb it once here rather than letting it surface
  // in the first connection assertion.
  beforeAll(async () => {
    startMock.mockResolvedValue(undefined);
    const warmStatus = vi.fn<StatusFn>();
    renderHook(() =>
      Code.useLanguageServer({
        monaco: MONACO,
        client: CLIENT,
        languageID: "arc",
        open: vi.fn().mockResolvedValue(makeStream()),
        onStatus: warmStatus,
      }),
    );
    await waitFor(() => expect(warmStatus.mock.calls.length).toBeGreaterThan(1));
  });

  beforeEach(() => {
    onStatus = vi.fn<StatusFn>();
    startMock.mockReset().mockResolvedValue(undefined);
    stopMock.mockReset().mockResolvedValue(undefined);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  describe("inactive gating", () => {
    it.each([
      { name: "monaco is absent", monaco: null, client: CLIENT },
      { name: "the client is absent", monaco: MONACO, client: null },
    ])(
      "should report inactive and not open a stream when $name",
      async ({ monaco, client }) => {
        const open = vi.fn();
        renderLSP({ monaco, client, open });
        await waitFor(() => expect(last().variant).toEqual("disabled"));
        expect(last().message).toEqual("Language server inactive");
        expect(open).not.toHaveBeenCalled();
      },
    );
  });

  describe("connection lifecycle", () => {
    it("should open the stream against the client and transition to connected", async () => {
      const stream = makeStream();
      const open = vi.fn().mockResolvedValue(stream);
      renderLSP({ open });
      await waitFor(() => expect(last().variant).toEqual("success"));
      expect(open).toHaveBeenCalledWith(CLIENT);
      expect(startMock).toHaveBeenCalled();
      expect(variants()).toEqual(["loading", "success"]);
      expect(statuses()[0].message).toEqual("Connecting to language server");
      expect(last().message).toEqual("Language server connected");
    });

    it("should tear down the client and stream and report inactive on unmount", async () => {
      const stream = makeStream();
      const open = vi.fn().mockResolvedValue(stream);
      const { unmount } = renderLSP({ open });
      await waitFor(() => expect(last().variant).toEqual("success"));
      onStatus.mockClear();
      unmount();
      await waitFor(() => expect(stopMock).toHaveBeenCalled());
      expect(stream.closeSend).toHaveBeenCalled();
      expect(last().variant).toEqual("disabled");
    });

    it("should not start a client when aborted while the stream is opening", async () => {
      const stream = makeStream();
      let resolveOpen: (s: Code.LSPStream) => void = () => {};
      const open = vi.fn(
        () =>
          new Promise<Code.LSPStream>((resolve) => {
            resolveOpen = resolve;
          }),
      );
      const { unmount } = renderLSP({ open });
      await waitFor(() => expect(open).toHaveBeenCalled());
      unmount();
      await act(async () => {
        resolveOpen(stream);
        await Promise.resolve();
      });
      expect(startMock).not.toHaveBeenCalled();
      expect(stream.closeSend).toHaveBeenCalled();
    });
  });

  describe("definition targets", () => {
    const MODULE = "arc://module/arc%3A0a8b6c3e-6f5c-4b0e-9d2a-1c7e4f3b2a10";
    const MODULE_ID = { type: "arc", key: "0a8b6c3e-6f5c-4b0e-9d2a-1c7e4f3b2a10" };
    const RANGE = { start: { line: 2, character: 7 }, end: { line: 2, character: 11 } };

    type ReadResource = NonNullable<Code.UseLanguageServerParams["readResource"]>;
    type Definition = { uri: FakeURI } | { targetUri: FakeURI };
    type ProvideDefinition = (
      document: unknown,
      position: unknown,
      token: unknown,
      next: () => Promise<Definition | Definition[] | null>,
    ) => Promise<unknown>;

    /**
     * Connects a language client, then asks it for a definition as Monaco does.
     * @returns a function that gives the client the answer of the server.
     */
    const connect = async (
      monaco: FakeMonaco,
      readResource?: ReadResource,
    ): Promise<{
      define: (answer: Definition | Definition[] | null) => Promise<unknown>;
      unmount: () => void;
    }> => {
      optionsMock.mockClear();
      const { unmount } = renderLSP({ monaco: asMonaco(monaco), readResource });
      await waitFor(() => expect(last().variant).toEqual("success"));
      const { provideDefinition } = optionsMock.mock.calls[0][0].middleware as {
        provideDefinition: ProvideDefinition;
      };
      return {
        define: async (answer) =>
          await provideDefinition(
            {},
            {},
            {},
            async () => await Promise.resolve(answer),
          ),
        unmount,
      };
    };

    it("should hold the text of a record that a definition names", async () => {
      const monaco = createFakeMonaco();
      const readResource = vi.fn<ReadResource>(async () => "export stage hold {}");
      const { define } = await connect(monaco, readResource);
      const answer = { uri: parseURI(MODULE), range: RANGE };
      expect(await define(answer)).toBe(answer);
      expect(readResource).toHaveBeenCalledExactlyOnceWith(CLIENT, MODULE_ID);
      expect(monaco.models.get(MODULE)).toEqual({
        value: "export stage hold {}",
        language: "plaintext",
      });
    });

    it("should hold the text of the target of a definition link", async () => {
      const monaco = createFakeMonaco();
      const { define } = await connect(monaco, async () => "export stage hold {}");
      await define([{ targetUri: parseURI(MODULE) }]);
      expect(monaco.models.get(MODULE)?.value).toEqual("export stage hold {}");
    });

    it("should take the current text of the record on each definition", async () => {
      const monaco = createFakeMonaco();
      const readResource = vi
        .fn<ReadResource>()
        .mockResolvedValueOnce("export stage hold {}")
        .mockResolvedValue("export stage vent {}");
      const { define } = await connect(monaco, readResource);
      await define({ uri: parseURI(MODULE) });
      await define({ uri: parseURI(MODULE) });
      expect(monaco.models.get(MODULE)?.value).toEqual("export stage vent {}");
    });

    it("should keep the text of a record that an editor holds too", async () => {
      const monaco = createFakeMonaco();
      const held = `${MODULE}/k3x9?stored`;
      monaco.editor.createModel("export stage vent {}", "arc", parseURI(held));
      const { define } = await connect(monaco, async () => "export stage hold {}");
      await define({ uri: parseURI(MODULE) });
      expect(monaco.models.get(MODULE)?.value).toEqual("export stage hold {}");
      expect(monaco.models.get(held)?.value).toEqual("export stage vent {}");
    });

    it("should read nothing for a target that names no record", async () => {
      const monaco = createFakeMonaco();
      const readResource = vi.fn<ReadResource>(async () => "export stage hold {}");
      const { define } = await connect(monaco, readResource);
      await define({ uri: parseURI("arc://automation/k3x9") });
      expect(readResource).not.toHaveBeenCalled();
      expect(monaco.models.size).toEqual(0);
    });

    it("should make no model for a record that has no text", async () => {
      const monaco = createFakeMonaco();
      const { define } = await connect(monaco, async () => null);
      await define({ uri: parseURI(MODULE) });
      expect(monaco.models.size).toEqual(0);
    });

    it("should make no model when the language reads no records", async () => {
      const monaco = createFakeMonaco();
      const { define } = await connect(monaco);
      const answer = { uri: parseURI(MODULE) };
      expect(await define(answer)).toBe(answer);
      expect(monaco.models.size).toEqual(0);
    });

    it("should still give the definition when the read fails", async () => {
      const logged = vi.spyOn(console, "error").mockImplementation(() => {});
      const monaco = createFakeMonaco();
      const failure = new Error("no access");
      const { define } = await connect(monaco, async () => {
        throw failure;
      });
      const answer = { uri: parseURI(MODULE) };
      expect(await define(answer)).toBe(answer);
      expect(logged).toHaveBeenCalledExactlyOnceWith(
        "failed to read the target of a definition",
        failure,
      );
      logged.mockRestore();
    });

    it("should dispose its models on unmount", async () => {
      const monaco = createFakeMonaco();
      const { define, unmount } = await connect(
        monaco,
        async () => "export stage a {}",
      );
      await define({ uri: parseURI(MODULE) });
      unmount();
      expect(monaco.models.size).toEqual(0);
    });
  });

  describe("reconnection", () => {
    it("should retry after a failed attempt and recover", async () => {
      vi.useFakeTimers();
      const stream = makeStream();
      const open = vi
        .fn()
        .mockRejectedValueOnce(new Error("server down"))
        .mockResolvedValue(stream);
      renderLSP({ open });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(50);
      });
      expect(open).toHaveBeenCalledTimes(1);
      expect(variants()).toContain("error");
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500);
      });
      expect(open).toHaveBeenCalledTimes(2);
      expect(last().variant).toEqual("success");
    });
  });
});
