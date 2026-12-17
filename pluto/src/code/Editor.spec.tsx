// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Code } from "@/code";

// Mock the Provider module — the real one pulls in the monaco-vscode-api runtime, whose
// deep CSS imports cannot be evaluated under Node's ESM loader. We feed Editor a fake
// monaco that implements only the surface Editor drives (mirrors lsp.spec mocking the
// language client and handing the hook a trivial monaco).
const { useMonacoMock, useLanguageMock } = vi.hoisted(() => ({
  useMonacoMock: vi.fn(),
  useLanguageMock: vi.fn(),
}));
vi.mock("@/code/Provider", () => ({
  useMonaco: useMonacoMock,
  useLanguage: useLanguageMock,
  useRetry: () => () => {},
}));

// useRenameAvailable dynamically imports this module to reach the LSP rename providers.
const { getServiceMock } = vi.hoisted(() => ({ getServiceMock: vi.fn() }));
vi.mock("@codingame/monaco-vscode-api/services", () => ({
  getService: getServiceMock,
  ILanguageFeaturesService: Symbol("ILanguageFeaturesService"),
}));

interface Disposable {
  dispose: () => void;
}

const makeEmitter = <T,>() => {
  const listeners = new Set<(e: T) => void>();
  const on = (cb: (e: T) => void): Disposable => {
    listeners.add(cb);
    return { dispose: () => listeners.delete(cb) };
  };
  const emit = (e: T): void => listeners.forEach((l) => l(e));
  return { on, emit, listeners };
};

const offsetToPosition = (text: string, offset: number) => {
  let lineNumber = 1;
  let column = 1;
  for (let i = 0; i < offset && i < text.length; i++)
    if (text[i] === "\n") {
      lineNumber++;
      column = 1;
    } else column++;
  return { lineNumber, column };
};

const positionToOffset = (text: string, line: number, column: number): number => {
  let offset = 0;
  let current = 1;
  while (current < line) {
    const nl = text.indexOf("\n", offset);
    if (nl === -1) break;
    offset = nl + 1;
    current++;
  }
  return offset + (column - 1);
};

interface Range {
  startLineNumber: number;
  startColumn: number;
  endLineNumber: number;
  endColumn: number;
}

interface Edit {
  range: Range;
  text: string;
}

// A model backed by a real string so Editor's offset/position math and minimal-edit
// reconciliation actually round-trip. notify forwards an applyEdits mutation to the
// owning editor's content emitter, as monaco's model→editor wiring does.
const createFakeModel = (initial: string, language: string, uri?: unknown) => {
  let value = initial;
  let notify: ((changes: unknown[]) => void) | null = null;
  const model = {
    uri,
    language,
    getValue: () => value,
    getValueLength: () => value.length,
    getPositionAt: (offset: number) => offsetToPosition(value, offset),
    applyEdits: vi.fn((edits: Edit[]) => {
      for (const edit of edits) {
        const start = positionToOffset(
          value,
          edit.range.startLineNumber,
          edit.range.startColumn,
        );
        const end = positionToOffset(
          value,
          edit.range.endLineNumber,
          edit.range.endColumn,
        );
        value = value.slice(0, start) + edit.text + value.slice(end);
      }
      notify?.(edits);
    }),
    dispose: vi.fn(),
    setValueDirect: (next: string) => {
      value = next;
    },
    _setNotify: (fn: (changes: unknown[]) => void) => {
      notify = fn;
    },
  };
  return model;
};

type FakeModel = ReturnType<typeof createFakeModel>;

const SEVERITY = { Hint: 1, Info: 2, Warning: 4, Error: 8 } as const;

interface Marker {
  severity: number;
  source?: string;
  code?: string | { value: string; target: string };
}

const createFakeEditor = (model: FakeModel) => {
  const content = makeEmitter<{ changes: unknown[] }>();
  const contextMenu = makeEmitter<{
    event: {
      posx: number;
      posy: number;
      preventDefault: () => void;
      stopPropagation: () => void;
    };
  }>();
  const cursor = makeEmitter<unknown>();
  model._setNotify((changes) => content.emit({ changes }));
  let position = { lineNumber: 1, column: 1 };
  let selection: Range | null = null;
  const decorationSets: unknown[][] = [];
  // Monaco renders its hover in this element of the editor's DOM node.
  const domNode = document.createElement("div");
  const widgets = domNode.appendChild(document.createElement("div"));
  widgets.className = "overflowingContentWidgets";
  const editor = {
    getModel: () => model,
    getDomNode: () => domNode,
    // Renders a marker row for each detail, as monaco's hover does. A marker with no
    // source and no code has no detail.
    showHover: (...details: (string | null)[]): HTMLElement[] =>
      details.map((detail) => {
        const row = widgets.appendChild(document.createElement("div"));
        row.className = "hover-row";
        const marker = row.appendChild(document.createElement("div"));
        marker.className = "marker hover-contents";
        marker.appendChild(document.createElement("span")).textContent = "message";
        if (detail != null)
          marker.appendChild(document.createElement("span")).textContent = detail;
        return marker;
      }),
    createDecorationsCollection: vi.fn(() => ({
      set: (next: unknown[]) => decorationSets.push(next),
      clear: vi.fn(),
    })),
    decorationSets,
    getValue: () => model.getValue(),
    getPosition: () => position,
    getSelection: () => selection,
    onDidChangeModelContent: content.on,
    onContextMenu: contextMenu.on,
    onDidChangeCursorPosition: cursor.on,
    focus: vi.fn(),
    trigger: vi.fn(),
    dispose: vi.fn(),
    setSelection: (s: Range | null) => {
      selection = s;
    },
    setPosition: (p: { lineNumber: number; column: number }) => {
      position = p;
    },
    userType: (next: string) => {
      model.setValueDirect(next);
      content.emit({ changes: [{ text: next }] });
    },
    emitCursor: cursor.emit,
    listeners: { content: content.listeners },
  };
  return editor;
};

type FakeEditor = ReturnType<typeof createFakeEditor>;

const createFakeMonaco = () => {
  let lastEditor: FakeEditor | null = null;
  let lastCreatedModel: FakeModel | null = null;
  let lastInputArea: HTMLTextAreaElement | null = null;
  let markers: Marker[] = [];
  const editor = {
    getModelMarkers: vi.fn(() => markers),
    create: vi.fn(
      (
        container: HTMLElement,
        options: {
          value?: string;
          model?: FakeModel;
          language?: string;
          theme?: string;
          scrollBeyondLastLine?: boolean;
          [key: string]: unknown;
        },
      ) => {
        const model =
          options.model ?? createFakeModel(options.value ?? "", options.language ?? "");
        const ed = createFakeEditor(model);
        (ed as FakeEditor & { options: unknown }).options = options;
        // Monaco holds keyboard focus in a hidden textarea inside the container.
        lastInputArea = document.createElement("textarea");
        container.appendChild(lastInputArea);
        lastEditor = ed;
        return ed;
      },
    ),
    createModel: vi.fn((value: string, language: string, uri: unknown) => {
      lastCreatedModel = createFakeModel(value, language, uri);
      return lastCreatedModel;
    }),
    setTheme: vi.fn(),
    InjectedTextCursorStops: { Both: 0, Right: 1, Left: 2, None: 3 },
  };
  return {
    editor,
    Uri: { parse: vi.fn((raw: string) => ({ raw, toString: () => raw })) },
    MarkerSeverity: { ...SEVERITY, 1: "Hint", 2: "Info", 4: "Warning", 8: "Error" },
    setMarkers: (next: Marker[]) => {
      markers = next;
    },
    CancellationTokenSource: class {
      token = { isCancellationRequested: false };
      cancel = vi.fn();
      dispose = vi.fn();
    },
    get editorInstance(): FakeEditor {
      if (lastEditor == null) throw new Error("editor not created");
      return lastEditor;
    },
    get inputArea(): HTMLTextAreaElement {
      if (lastInputArea == null) throw new Error("editor not created");
      return lastInputArea;
    },
    get createdModel(): FakeModel | null {
      return lastCreatedModel;
    },
  };
};

type FakeMonaco = ReturnType<typeof createFakeMonaco>;

const setRenameProviders = (providers: unknown[]): void => {
  getServiceMock.mockReturnValue({
    renameProvider: { ordered: () => providers },
  });
};

let monaco: FakeMonaco;

const renderEditor = (props: Partial<Parameters<typeof Code.Editor>[0]> = {}) =>
  render(<Code.Editor language="arc" {...props} />);

describe("Editor", () => {
  beforeEach(() => {
    monaco = createFakeMonaco();
    useMonacoMock.mockReturnValue(monaco);
    useLanguageMock.mockReturnValue(undefined);
    setRenameProviders([]);
  });

  afterEach(() => {
    vi.clearAllMocks();
  });

  describe("initialization", () => {
    it("should create a monaco editor inside the container", () => {
      renderEditor({ initialValue: "hello" });
      expect(monaco.editor.create).toHaveBeenCalledTimes(1);
      const [container, options] = monaco.editor.create.mock.calls[0];
      expect(container).toBeInstanceOf(HTMLElement);
      expect(options).toMatchObject({
        value: "hello",
        language: "arc",
        automaticLayout: true,
        formatOnType: true,
      });
    });

    it("should always auto-close quotes so f-string prefixes close", () => {
      renderEditor();
      expect(monaco.editor.create.mock.calls[0][1]).toMatchObject({
        autoClosingQuotes: "always",
      });
    });

    it("should default scrollBeyondLastLine to false", () => {
      renderEditor();
      expect(monaco.editor.create.mock.calls[0][1]).toMatchObject({
        scrollBeyondLastLine: false,
      });
    });

    it("should honor the scrollBeyondLastLine override", () => {
      renderEditor({ scrollBeyondLastLine: true });
      expect(monaco.editor.create.mock.calls[0][1]).toMatchObject({
        scrollBeyondLastLine: true,
      });
    });

    it("should create a regular model from value and language when not a block", () => {
      renderEditor({ initialValue: "x" });
      expect(monaco.editor.createModel).not.toHaveBeenCalled();
      const options = monaco.editor.create.mock.calls[0][1];
      expect(options.value).toEqual("x");
      expect(options.language).toEqual("arc");
      expect(options.model).toBeUndefined();
    });

    it("should create a block model with a custom arc:// uri when isBlock is set", () => {
      renderEditor({ initialValue: "y", isBlock: true });
      expect(monaco.Uri.parse).toHaveBeenCalledTimes(1);
      const uri = monaco.Uri.parse.mock.calls[0][0];
      expect(uri).toMatch(/^arc:\/\/block\/[^?#]+#/);
      expect(monaco.editor.createModel).toHaveBeenCalledWith(
        "y",
        "arc",
        expect.anything(),
      );
      const options = monaco.editor.create.mock.calls[0][1];
      expect(options.model).toBe(monaco.createdModel);
      expect(options.value).toBeUndefined();
      expect(options.language).toBeUndefined();
    });

    it("should create a module model with a custom arc:// uri when isModule is set", () => {
      renderEditor({ initialValue: "z", isModule: true });
      expect(monaco.Uri.parse).toHaveBeenCalledTimes(1);
      const uri = monaco.Uri.parse.mock.calls[0][0];
      expect(uri).toMatch(/^arc:\/\/module\/[^?]+$/);
      expect(monaco.editor.createModel).toHaveBeenCalledWith(
        "z",
        "arc",
        expect.anything(),
      );
    });

    const resource = arc.resourceID("6d2e4c1a-0b9f-4f6e-9a51-3f1d2c7b8e90");
    const random = "[^/#?]+";
    interface URISpec {
      name: string;
      props: Partial<Parameters<typeof Code.Editor>[0]>;
      pattern: RegExp;
    }
    const specs: URISpec[] = [
      {
        name: "an automation",
        props: { resource },
        pattern: new RegExp(`^arc://automation/arc:${resource.key}/${random}$`),
      },
      {
        name: "a module",
        props: { resource, isModule: true },
        pattern: new RegExp(`^arc://module/arc:${resource.key}/${random}$`),
      },
      {
        name: "a block",
        props: { resource, isBlock: true },
        pattern: new RegExp(`^arc://block/arc:${resource.key}/${random}#${random}$`),
      },
      {
        name: "the stored text of an automation",
        props: { resource, stored: true },
        pattern: new RegExp(
          `^arc://automation/arc:${resource.key}/${random}\\?stored$`,
        ),
      },
      {
        name: "the stored text of a module",
        props: { resource, isModule: true, stored: true },
        pattern: new RegExp(`^arc://module/arc:${resource.key}/${random}\\?stored$`),
      },
      {
        name: "the stored text of a block",
        props: { resource, isBlock: true, stored: true },
        pattern: new RegExp(
          `^arc://block/arc:${resource.key}/${random}\\?stored#${random}$`,
        ),
      },
      {
        name: "a module with no resource",
        props: { isModule: true },
        pattern: new RegExp(`^arc://module/${random}$`),
      },
      {
        name: "a block with no resource",
        props: { isBlock: true },
        pattern: new RegExp(`^arc://block/${random}#${random}$`),
      },
      {
        name: "the stored text of an automation with no resource",
        props: { stored: true },
        pattern: new RegExp(`^arc://automation/${random}\\?stored$`),
      },
      {
        name: "the stored text of a module with no resource",
        props: { isModule: true, stored: true },
        pattern: new RegExp(`^arc://module/${random}\\?stored$`),
      },
      {
        name: "the stored text of a block with no resource",
        props: { isBlock: true, stored: true },
        pattern: new RegExp(`^arc://block/${random}\\?stored#${random}$`),
      },
    ];
    it.each(specs)(
      "should create the model of $name at its uri",
      ({ props, pattern }) => {
        renderEditor({ initialValue: "w", ...props });
        expect(monaco.Uri.parse).toHaveBeenCalledTimes(1);
        expect(monaco.Uri.parse.mock.calls[0][0]).toMatch(pattern);
        expect(monaco.editor.createModel).toHaveBeenCalledWith(
          "w",
          "arc",
          expect.anything(),
        );
      },
    );
  });

  describe("change propagation", () => {
    it("should invoke onValueChange and onEdit on a user edit", () => {
      const onValueChange = vi.fn();
      const onEdit = vi.fn();
      renderEditor({ initialValue: "a", onValueChange, onEdit });
      act(() => monaco.editorInstance.userType("ab"));
      expect(onValueChange).toHaveBeenCalledWith("ab");
      expect(onEdit).toHaveBeenCalledTimes(1);
      expect(onEdit.mock.calls[0][0]).toEqual([{ text: "ab" }]);
    });
  });

  describe("imperative setValue", () => {
    it("should reconcile the model as a single minimal edit", () => {
      const ref = createRef<Code.EditorHandle>();
      renderEditor({ initialValue: "abc\ndef", ref });
      act(() => ref.current?.setValue("abc\nXef"));
      const model = monaco.editorInstance.getModel();
      expect(model.getValue()).toEqual("abc\nXef");
      expect(model.applyEdits).toHaveBeenCalledTimes(1);
      const edit = model.applyEdits.mock.calls[0][0][0];
      expect(edit.text).toEqual("X");
      expect(edit.range).toEqual({
        startLineNumber: 2,
        startColumn: 1,
        endLineNumber: 2,
        endColumn: 2,
      });
    });

    it("should be a no-op when the model already holds the value", () => {
      const ref = createRef<Code.EditorHandle>();
      renderEditor({ initialValue: "same", ref });
      act(() => ref.current?.setValue("same"));
      expect(monaco.editorInstance.getModel().applyEdits).not.toHaveBeenCalled();
    });

    it("should not fire onValueChange or onEdit for a programmatic edit", () => {
      const onValueChange = vi.fn();
      const onEdit = vi.fn();
      const ref = createRef<Code.EditorHandle>();
      renderEditor({ initialValue: "a", onValueChange, onEdit, ref });
      act(() => ref.current?.setValue("abc"));
      expect(monaco.editorInstance.getModel().getValue()).toEqual("abc");
      expect(onValueChange).not.toHaveBeenCalled();
      expect(onEdit).not.toHaveBeenCalled();
    });
  });

  describe("theme", () => {
    it("should use the plain monaco theme for a language without a custom theme", () => {
      renderEditor();
      expect(monaco.editor.create.mock.calls[0][1].theme).toEqual("vs");
      expect(monaco.editor.setTheme).toHaveBeenCalledWith("vs");
    });

    it("should use a VS Code base theme for a language with a custom theme", () => {
      useLanguageMock.mockReturnValue({
        name: "arc",
        configuration: "{}",
        grammar: { scopeName: "source.arc", raw: "{}" },
        theme: { semanticTokenColors: { dark: {}, light: {} } },
      } satisfies Code.Language);
      renderEditor();
      expect(monaco.editor.create.mock.calls[0][1].theme).toEqual(
        Code.BASE_THEMES.light,
      );
      expect(monaco.editor.setTheme).toHaveBeenCalledWith(Code.BASE_THEMES.light);
    });
  });

  describe("extensions", () => {
    it("should apply the editor extensions passed as a prop", () => {
      const dispose = vi.fn();
      const ext: Code.EditorExtension = vi.fn(() => ({ dispose }));
      renderEditor({ extensions: [ext] });
      expect(ext).toHaveBeenCalledWith(monaco.editorInstance);
    });

    it("should fall back to the language's editorExtensions when no prop is given", () => {
      const langExt: Code.EditorExtension = vi.fn(() => ({ dispose: vi.fn() }));
      useLanguageMock.mockReturnValue({
        name: "arc",
        configuration: "{}",
        grammar: { scopeName: "source.arc", raw: "{}" },
        editorExtensions: [langExt],
      } satisfies Code.Language);
      renderEditor();
      expect(langExt).toHaveBeenCalledWith(monaco.editorInstance);
    });

    it("should prefer the prop extensions over the language's", () => {
      const propExt: Code.EditorExtension = vi.fn(() => ({ dispose: vi.fn() }));
      const langExt: Code.EditorExtension = vi.fn(() => ({ dispose: vi.fn() }));
      useLanguageMock.mockReturnValue({
        name: "arc",
        configuration: "{}",
        grammar: { scopeName: "source.arc", raw: "{}" },
        editorExtensions: [langExt],
      } satisfies Code.Language);
      renderEditor({ extensions: [propExt] });
      expect(propExt).toHaveBeenCalledWith(monaco.editorInstance);
      expect(langExt).not.toHaveBeenCalled();
    });

    it("should dispose the extensions on unmount", () => {
      const dispose = vi.fn();
      const ext: Code.EditorExtension = vi.fn(() => ({ dispose }));
      const { unmount } = renderEditor({ extensions: [ext] });
      unmount();
      expect(dispose).toHaveBeenCalledTimes(1);
    });
  });

  describe("teardown", () => {
    it("should dispose the editor and its listeners on unmount", () => {
      const { unmount } = renderEditor();
      const editor = monaco.editorInstance;
      expect(editor.listeners.content.size).toBeGreaterThan(0);
      unmount();
      expect(editor.dispose).toHaveBeenCalledTimes(1);
      expect(editor.listeners.content.size).toEqual(0);
    });

    it("should dispose the block model on unmount", () => {
      const { unmount } = renderEditor({ isBlock: true });
      const model = monaco.createdModel;
      unmount();
      expect(model?.dispose).toHaveBeenCalledTimes(1);
    });

    it("should stop propagating changes after the editor is torn down", () => {
      const onValueChange = vi.fn();
      const { unmount } = renderEditor({ onValueChange });
      const editor = monaco.editorInstance;
      unmount();
      act(() => editor.userType("after"));
      expect(onValueChange).not.toHaveBeenCalled();
    });
  });

  describe("placeholder", () => {
    const PLACEHOLDER = "write something";

    it("should inject the placeholder while the document is empty", () => {
      renderEditor({ placeholder: PLACEHOLDER });
      const [decorations] = monaco.editorInstance.decorationSets;
      expect(decorations).toEqual([
        {
          range: { startLineNumber: 1, startColumn: 1, endLineNumber: 1, endColumn: 1 },
          options: {
            // Without showIfCollapsed monaco drops the decoration: its range is empty.
            showIfCollapsed: true,
            after: {
              content: PLACEHOLDER,
              inlineClassName: "pluto-editor__placeholder",
              // None keeps a click from parking the caret after the placeholder.
              cursorStops: 3,
            },
          },
        },
      ]);
    });

    it("should not inject a placeholder when the document already has content", () => {
      renderEditor({ placeholder: PLACEHOLDER, initialValue: "on x" });
      expect(monaco.editorInstance.decorationSets).toHaveLength(0);
    });

    it("should drop the placeholder once, on the edit that fills the document", () => {
      renderEditor({ placeholder: PLACEHOLDER });
      const editor = monaco.editorInstance;
      act(() => editor.userType("o"));
      act(() => editor.userType("on"));
      expect(editor.decorationSets).toHaveLength(2);
      expect(editor.decorationSets[1]).toEqual([]);
    });

    it("should restore the placeholder when the document is emptied again", () => {
      renderEditor({ placeholder: PLACEHOLDER });
      const editor = monaco.editorInstance;
      act(() => editor.userType("on"));
      act(() => editor.userType(""));
      expect(editor.decorationSets).toHaveLength(3);
      expect(editor.decorationSets[2]).toHaveLength(1);
    });

    it("should leave decorations alone when no placeholder is given", () => {
      renderEditor();
      expect(monaco.editorInstance.decorationSets).toHaveLength(0);
    });
  });

  describe("autoFocus", () => {
    it("should focus the editor a frame after creation", () => {
      const frames: FrameRequestCallback[] = [];
      vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => {
        frames.push(cb);
        return frames.length;
      });
      renderEditor({ autoFocus: true });
      const editor = monaco.editorInstance;
      // A frame late, so the teardown of whatever opened the editor cannot reclaim
      // focus.
      expect(editor.focus).not.toHaveBeenCalled();
      act(() => frames.forEach((f) => f(0)));
      expect(editor.focus).toHaveBeenCalledTimes(1);
    });

    it("should not focus the editor when autoFocus is unset", () => {
      renderEditor();
      expect(monaco.editorInstance.focus).not.toHaveBeenCalled();
    });

    it("should cancel the pending frame when torn down before it runs", () => {
      vi.spyOn(window, "requestAnimationFrame").mockReturnValue(7);
      const cancel = vi
        .spyOn(window, "cancelAnimationFrame")
        .mockImplementation(vi.fn());
      const { unmount } = renderEditor({ autoFocus: true });
      unmount();
      expect(cancel).toHaveBeenCalledWith(7);
    });
  });

  describe("commands", () => {
    let context: Shortcut.ContextValue | undefined;
    const Bench = () => {
      context = Shortcut.useContext();
      return <Code.Editor language="arc" />;
    };
    const renderWithShortcuts = () =>
      render(
        <Shortcut.Provider>
          <Bench />
        </Shortcut.Provider>,
      );

    // Accepts a rename only at the start of the line.
    const RENAME_AT_START = {
      resolveRenameLocation: (_: unknown, position: { column: number }) =>
        position.column === 1
          ? { range: {}, text: "a" }
          : { rejectReason: "not a symbol" },
    };

    it("should format the code when the format command runs", () => {
      renderWithShortcuts();
      expect(context?.run(Code.FORMAT_COMMAND)).toBe(true);
      expect(monaco.editorInstance.trigger).toHaveBeenCalledWith(
        "contextMenu",
        "editor.action.formatDocument",
        null,
      );
    });

    it("should rename the symbol under the cursor when the rename command runs", async () => {
      setRenameProviders([RENAME_AT_START]);
      renderWithShortcuts();
      await waitFor(() => expect(context?.available(Code.RENAME_COMMAND)).toBe(true));
      expect(context?.run(Code.RENAME_COMMAND)).toBe(true);
      expect(monaco.editorInstance.trigger).toHaveBeenCalledWith(
        "contextMenu",
        "editor.action.rename",
        null,
      );
    });

    it("should not provide rename while the cursor is not on a renameable symbol", async () => {
      setRenameProviders([RENAME_AT_START]);
      renderWithShortcuts();
      await waitFor(() => expect(context?.available(Code.RENAME_COMMAND)).toBe(true));
      const editor = monaco.editorInstance;
      act(() => {
        editor.setPosition({ lineNumber: 1, column: 3 });
        editor.emitCursor({});
      });
      await waitFor(() => expect(context?.available(Code.RENAME_COMMAND)).toBe(false));
      expect(context?.run(Code.RENAME_COMMAND)).toBe(false);
      expect(editor.trigger).not.toHaveBeenCalled();
    });

    it("should not provide rename and should report when a provider fails", async () => {
      const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
      const err = new Error("boom");
      setRenameProviders([{ resolveRenameLocation: () => Promise.reject(err) }]);
      renderWithShortcuts();
      await waitFor(() =>
        expect(consoleError).toHaveBeenCalledWith(
          "failed to check rename availability",
          err,
        ),
      );
      expect(context?.available(Code.RENAME_COMMAND)).toBe(false);
      consoleError.mockRestore();
    });

    it("should not report a provider failure after the cursor moves on", async () => {
      const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
      let rejectFirst: (err: Error) => void = () => {};
      const resolveRenameLocation = vi
        .fn()
        .mockImplementationOnce(
          () =>
            new Promise((_, reject) => {
              rejectFirst = reject;
            }),
        )
        .mockReturnValue({ range: {}, text: "a" });
      setRenameProviders([{ resolveRenameLocation }]);
      renderWithShortcuts();
      await waitFor(() => expect(resolveRenameLocation).toHaveBeenCalledTimes(1));
      act(() => monaco.editorInstance.emitCursor({}));
      await waitFor(() => expect(context?.available(Code.RENAME_COMMAND)).toBe(true));
      rejectFirst(new Error("abandoned"));
      await act(async () => await Promise.resolve());
      expect(consoleError).not.toHaveBeenCalled();
      expect(context?.available(Code.RENAME_COMMAND)).toBe(true);
      consoleError.mockRestore();
    });
  });

  describe("escape", () => {
    // Stands for a dialog around the editor, which Escape closes.
    const renderInDialog = (onCancel: Mock) => {
      const Dialog = () => {
        Shortcut.useCommand(Shortcut.CANCEL_COMMAND, onCancel);
        return <Code.Editor language="arc" />;
      };
      return render(
        <Shortcut.Provider>
          <Shortcut.Area active>
            <Dialog />
          </Shortcut.Area>
        </Shortcut.Provider>,
      );
    };

    const pressEscape = (target: HTMLElement) => {
      fireEvent.keyDown(target, { key: "Escape", code: "Escape" });
      fireEvent.keyUp(target, { key: "Escape", code: "Escape" });
    };

    it("should blur the editor without closing the dialog around it", () => {
      const onCancel = vi.fn();
      renderInDialog(onCancel);
      const { inputArea } = monaco;
      inputArea.focus();
      pressEscape(inputArea);
      expect(document.activeElement).not.toBe(inputArea);
      expect(onCancel).not.toHaveBeenCalled();
    });

    it("should let a second press close the dialog", () => {
      const onCancel = vi.fn();
      renderInDialog(onCancel);
      const { inputArea } = monaco;
      inputArea.focus();
      pressEscape(inputArea);
      pressEscape(document.body);
      expect(onCancel).toHaveBeenCalledOnce();
    });

    it("should not claim a press made outside the editor", () => {
      const onCancel = vi.fn();
      renderInDialog(onCancel);
      pressEscape(document.body);
      expect(onCancel).toHaveBeenCalledOnce();
    });
  });

  describe("hover severity", () => {
    const SOURCE = "arc-analyzer";
    const WARNING: Marker = { severity: SEVERITY.Warning, source: SOURCE, code: "W1" };
    const ERROR: Marker = { severity: SEVERITY.Error, source: SOURCE, code: "E1" };

    const hoverSeverities = async (
      markers: Marker[],
      ...details: (string | null)[]
    ): Promise<(string | undefined)[]> => {
      renderEditor();
      monaco.setMarkers(markers);
      const rows = monaco.editorInstance.showHover(...details);
      await waitFor(() => expect(rows[0].dataset.severity).toBeDefined());
      return rows.map((row) => row.dataset.severity);
    };

    it("should color a warning that has a code as a warning", async () => {
      expect(await hoverSeverities([WARNING], `${SOURCE}(W1)`)).toEqual(["warning"]);
    });

    it("should color a warning that has a linked code as a warning", async () => {
      const code = { value: "W1", target: "https://example.com/w1" };
      expect(await hoverSeverities([{ ...WARNING, code }], `${SOURCE}W1`)).toEqual([
        "warning",
      ]);
    });

    it("should color a warning that has no code as an error", async () => {
      const markers = [{ severity: SEVERITY.Warning, source: SOURCE }];
      expect(await hoverSeverities(markers, SOURCE)).toEqual(["error"]);
    });

    it("should color a marker that has no source and no code as an error", async () => {
      const markers = [{ severity: SEVERITY.Warning }];
      expect(await hoverSeverities(markers, null)).toEqual(["error"]);
    });

    it("should color two warnings as warnings", async () => {
      const second = { ...WARNING, code: "W2" };
      expect(
        await hoverSeverities([WARNING, second], `${SOURCE}(W1)`, `${SOURCE}(W2)`),
      ).toEqual(["warning", "warning"]);
    });

    it("should color a warning next to an error as an error", async () => {
      expect(
        await hoverSeverities([WARNING, ERROR], `${SOURCE}(W1)`, `${SOURCE}(E1)`),
      ).toEqual(["error", "error"]);
    });

    it("should color a warning next to a row that has no code as an error", async () => {
      const markers = [WARNING, { severity: SEVERITY.Warning, source: SOURCE }];
      expect(await hoverSeverities(markers, `${SOURCE}(W1)`, SOURCE)).toEqual([
        "error",
        "error",
      ]);
    });

    it("should color an info marker as info", async () => {
      const markers = [{ severity: SEVERITY.Info, source: SOURCE, code: "I1" }];
      expect(await hoverSeverities(markers, `${SOURCE}(I1)`)).toEqual(["info"]);
    });

    it("should stop watching the hover on unmount", async () => {
      const { unmount } = renderEditor();
      const editor = monaco.editorInstance;
      unmount();
      monaco.setMarkers([WARNING]);
      const [row] = editor.showHover(`${SOURCE}(W1)`);
      await act(async () => {});
      expect(row.dataset.severity).toBeUndefined();
    });
  });

  describe("loading", () => {
    it("should render the loading node while monaco is initializing", () => {
      const pending = new Promise<never>(() => {});
      useMonacoMock.mockImplementation(() => {
        // Suspense suspends on a thrown promise; this is how useMonaco signals it is
        // still initializing.
        // eslint-disable-next-line @typescript-eslint/only-throw-error
        throw pending;
      });
      renderEditor({ loading: <div>booting</div> });
      expect(screen.getByText("booting")).toBeTruthy();
    });
  });
});
