// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/code/Editor.css";

import type { ILanguageFeaturesService } from "@codingame/monaco-vscode-api/services";
import { resource } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Theming } from "@synnaxlabs/lyra/theming";
import { binary, id, scheduler, TimeSpan } from "@synnaxlabs/x";
import {
  type ReactNode,
  type Ref,
  type RefObject,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";

import type { EditorExtension } from "@/code/language";
import { type Monaco, useLanguage, useMonaco, useRetry } from "@/code/Provider";
import { text } from "@/code/text";
import { useTheme } from "@/code/theme";
import { useDropChannels } from "@/code/useDropChannels";
import { CSS } from "@/css";
import { Errors } from "@/errors";

/** Renames the symbol at the cursor. */
export const RENAME_COMMAND = "code_rename";
/** Formats the code. */
export const FORMAT_COMMAND = "code_format";

const ZERO_OPTIONS: Monaco.editor.IEditorConstructionOptions = {
  automaticLayout: true,
  minimap: { enabled: false },
  bracketPairColorization: { enabled: false },
  lineNumbersMinChars: 3,
  folding: true,
  links: false,
  contextmenu: false,
  renderControlCharacters: false,
  renderWhitespace: "none",
  scrollBeyondLastLine: false,
  wordWrap: "off",
  renderLineHighlight: "none",
  formatOnPaste: false,
  formatOnType: true,
  suggestOnTriggerCharacters: true,
  showFoldingControls: "mouseover",
  hover: { above: false },
  autoClosingQuotes: "always",
};

const PLAIN_OPTIONS: Monaco.editor.IEditorConstructionOptions = {
  lineNumbers: "off",
  lineNumbersMinChars: 0,
  lineDecorationsWidth: 0,
  glyphMargin: false,
  folding: false,
  occurrencesHighlight: "off",
  overviewRulerLanes: 0,
  overviewRulerBorder: false,
  hideCursorInOverviewRuler: true,
  // The line height of a code preview, as a multiple of the font size.
  lineHeight: 1.6,
  // The browser breaks a long line where it breaks the line of a preview.
  wordWrap: "on",
  wrappingStrategy: "advanced",
  wrappingIndent: "none",
  // The editor shows all of its text, so the wheel scrolls what holds it.
  scrollbar: {
    vertical: "hidden",
    verticalScrollbarSize: 0,
    horizontal: "hidden",
    alwaysConsumeMouseWheel: false,
  },
};

// applyMinimalEdit reflects next into the model as the single contiguous edit that
// turns its current value into it, so the local cursor and selection survive a
// programmatic set.
const applyMinimalEdit = (model: Monaco.editor.ITextModel, next: string): void => {
  const old = model.getValue();
  if (old === next) return;
  const d = text.diff(old, next);
  const start = model.getPositionAt(text.utf16Offset(old, d.index));
  const end = model.getPositionAt(text.utf16Offset(old, d.index + d.deleteCount));
  model.applyEdits([
    {
      range: {
        startLineNumber: start.lineNumber,
        startColumn: start.column,
        endLineNumber: end.lineNumber,
        endColumn: end.column,
      },
      text: d.insert,
    },
  ]);
};

/** EditorHandle is the imperative surface an Editor exposes through its ref, for
 * consumers that own the editor's text and update it programmatically rather than
 * through React state. */
export interface EditorHandle {
  /** setValue reconciles the editor's model to next as a minimal edit, preserving the
   * local cursor and selection. It is a no-op when the model already holds next, and
   * does not call onValueChange or onEdit, since the edit did not come from the user.
   */
  setValue: (next: string) => void;
}

/** A span of the document that the language server gives a semantic type. */
export interface SemanticToken {
  /** The type from the legend of the language server, such as "channel". */
  type: string;
  /** The text of the document that the token covers. */
  text: string;
  /** The offset in the document of the first character of the token. */
  offset: number;
}

interface UseProps {
  initialValue?: string;
  onValueChange?: (value: string) => void;
  onEdit?: (changes: readonly Monaco.editor.IModelContentChange[]) => void;
  language: string;
  isBlock?: boolean;
  /** isModule marks the document as an Arc module for the language server. */
  isModule?: boolean;
  /**
   * resource is the stored record that the document edits, so that the language server
   * can check the document as it checks the record. Read when the editor is created.
   */
  resource?: resource.ID;
  /**
   * stored marks the document as the live text of a stored record, such as an Arc or a
   * calculation. The language server gives it no edits of a channel rename, since the
   * Core edits the stored text.
   */
  stored?: boolean;
  scrollBeyondLastLine?: boolean;
  /** plain draws the text as a code preview does: in its typeface and line height, with
   * no line numbers, fold controls, or ruler. A long line wraps, and the editor is as
   * tall as its text. Read when the editor is created. */
  plain?: boolean;
  openContextMenu?: Menu.ContextMenuProps["open"];
  extensions?: EditorExtension[];
  /** placeholder is ghost text shown on the first line while the document is empty. It
   * is injected, so it never enters the model or the user's selection. Read when the
   * editor is created. */
  placeholder?: string;
  /** autoFocus places the cursor in the editor once it is created. Read when the editor
   * is created. */
  autoFocus?: boolean;
  /**
   * Called with the semantic tokens of the document, and the text they cover, when the
   * editor opens, when a language server registers, and each time the server says that
   * its tokens changed. A change of text alone gives no call: the server says that its
   * tokens changed once it has analyzed the new text.
   */
  onSemanticTokensChange?: (tokens: SemanticToken[], text: string) => void;
}

const PLACEHOLDER_RANGE: Monaco.IRange = {
  startLineNumber: 1,
  startColumn: 1,
  endLineNumber: 1,
  endColumn: 1,
};

// showIfCollapsed is load-bearing: the range is empty, so monaco renders nothing
// without it. Injected text takes a cursor stop on both sides by default, letting a
// click park the caret after the placeholder, so the placeholder takes neither stop.
const renderPlaceholder =
  (content: string, mon: Pick<typeof Monaco, "editor">): EditorExtension =>
  (editor) => {
    const model = editor.getModel();
    if (model == null) return { dispose: () => {} };
    const decorations = editor.createDecorationsCollection();
    const decoration: Monaco.editor.IModelDeltaDecoration = {
      range: PLACEHOLDER_RANGE,
      options: {
        showIfCollapsed: true,
        after: {
          content,
          inlineClassName: CSS.BE("editor", "placeholder"),
          cursorStops: mon.editor.InjectedTextCursorStops.None,
        },
      },
    };
    let shown = false;
    const render = () => {
      const show = model.getValueLength() === 0;
      if (show === shown) return;
      shown = show;
      decorations.set(show ? [decoration] : []);
    };
    render();
    const contentDispose = editor.onDidChangeModelContent(render);
    return {
      dispose: () => {
        contentDispose.dispose();
        decorations.clear();
      },
    };
  };

const fitText: EditorExtension = (editor) => {
  const fit = () => {
    editor.getContainerDomNode().style.height = `${editor.getContentHeight()}px`;
  };
  fit();
  return editor.onDidContentSizeChange(fit);
};

// A frame's delay: whatever opened the editor tears its own DOM down after the editor
// mounts, and that teardown drops focus back onto the body.
const focusNextFrame: EditorExtension = (editor) => {
  const frame = requestAnimationFrame(() => editor.focus());
  return { dispose: () => cancelAnimationFrame(frame) };
};

interface UseReturn {
  containerRef: RefObject<HTMLDivElement | null>;
  editorRef: RefObject<Monaco.editor.IStandaloneCodeEditor | null>;
  cursorRenameable: boolean;
  handle: EditorHandle;
}

// Query the registered rename providers for the model and ask each one
// whether the symbol at position can be renamed (LSP prepareRename). Any
// non-null, non-rejection result means the editor's rename action would
// succeed at that position. Returns false if no provider opts in.
const checkRenameAvailable = async (
  monaco: typeof Monaco,
  features: ILanguageFeaturesService,
  model: Monaco.editor.ITextModel,
  position: Monaco.Position,
  signal: AbortSignal,
): Promise<boolean> => {
  const providers = features.renameProvider.ordered(model);
  if (providers.length === 0) return false;
  const tokenSource = new monaco.CancellationTokenSource();
  signal.addEventListener("abort", () => tokenSource.cancel(), { once: true });
  try {
    for (const provider of providers) {
      if (provider.resolveRenameLocation == null) return true;
      const result = await provider.resolveRenameLocation(
        model,
        position,
        tokenSource.token,
      );
      if (signal.aborted) return false;
      if (result != null && result.rejectReason == null) return true;
    }
    return false;
  } finally {
    tokenSource.dispose();
  }
};

const RENAME_CHECK_DEBOUNCE = TimeSpan.milliseconds(80);

// A failed import is logged here, once, and resolves to null.
const resolveLanguageFeatures = (): Promise<ILanguageFeaturesService | null> =>
  import("@codingame/monaco-vscode-api/services")
    .then(({ getService, ILanguageFeaturesService }) =>
      getService(ILanguageFeaturesService),
    )
    .catch((err: unknown) => {
      console.error("failed to resolve language features service", err);
      return null;
    });

const BLOCK_FRAGMENT = binary.encodeBase64(
  new TextEncoder().encode(JSON.stringify({ is_block: true })),
  { alphabet: "base64url" },
);

const createURI = (kind: string, res?: resource.ID): string => {
  const path = res == null ? id.create() : `${resource.idToString(res)}/${id.create()}`;
  return `arc://${kind}/${path}`;
};

const createCustomURI = (
  isBlock: boolean,
  isModule: boolean,
  stored: boolean,
  res?: resource.ID,
): string | undefined => {
  const query = stored ? "?stored" : "";
  if (isBlock) return `${createURI("block", res)}${query}#${BLOCK_FRAGMENT}`;
  if (isModule) return `${createURI("module", res)}${query}`;
  if (stored || res != null) return `${createURI("automation", res)}${query}`;
  return undefined;
};

const setValueSuppressed = (
  model: Monaco.editor.ITextModel,
  next: string,
  suppressChange: RefObject<boolean>,
): void => {
  suppressChange.current = true;
  try {
    applyMinimalEdit(model, next);
  } finally {
    suppressChange.current = false;
  }
};

// useRenameAvailable reports whether the editor's rename action would succeed at the
// current cursor position, re-probing the LSP rename providers (debounced) on each
// cursor move. It returns false while no editor or monaco instance is available.
const useRenameAvailable = (
  editor: Monaco.editor.IStandaloneCodeEditor | null,
  monaco: typeof Monaco | null,
): boolean => {
  const [renameable, setRenameable] = useState(false);
  useEffect(() => {
    if (editor == null || monaco == null) {
      setRenameable(false);
      return;
    }
    // Resolve the language features service once — it is stable across the editor's
    // lifetime. Checks scheduled before it resolves run once it lands. A failed import
    // leaves every later check unavailable.
    const featuresPromise = resolveLanguageFeatures();

    let abort: AbortController | null = null;
    const run = () => {
      abort?.abort();
      const ctrl = new AbortController();
      abort = ctrl;
      const model = editor.getModel();
      const position = editor.getPosition();
      if (model == null || position == null) {
        setRenameable(false);
        return;
      }
      const check = async (): Promise<void> => {
        const features = await featuresPromise;
        if (ctrl.signal.aborted) return;
        if (features == null) return setRenameable(false);
        const available = await checkRenameAvailable(
          monaco,
          features,
          model,
          position,
          ctrl.signal,
        );
        if (!ctrl.signal.aborted) setRenameable(available);
      };
      check().catch((err: unknown) => {
        // An abandoned check cancels its provider token, so only a live failure is
        // worth reporting.
        if (ctrl.signal.aborted) return;
        setRenameable(false);
        console.error("failed to check rename availability", err);
      });
    };
    const debounced = scheduler.debounce(run, RENAME_CHECK_DEBOUNCE);
    const cursorDispose = editor.onDidChangeCursorPosition(debounced);
    run();
    return () => {
      debounced.cancel();
      abort?.abort();
      cursorDispose.dispose();
    };
  }, [editor, monaco]);
  return renameable;
};

const SEMANTIC_TOKENS_DEBOUNCE = TimeSpan.milliseconds(250);

// Each token is five numbers: the line from the last token, the start from the last
// token on the same line, the length, the type in the legend, and the modifiers.
const decodeSemanticTokens = (
  model: Monaco.editor.ITextModel,
  data: Uint32Array,
  types: string[],
): SemanticToken[] => {
  const tokens: SemanticToken[] = [];
  let line = 0;
  let start = 0;
  for (let i = 0; i + 4 < data.length; i += 5) {
    const deltaLine = data[i];
    line += deltaLine;
    start = deltaLine === 0 ? start + data[i + 1] : data[i + 1];
    const type = types[data[i + 3]];
    if (type == null) continue;
    const range = {
      startLineNumber: line + 1,
      startColumn: start + 1,
      endLineNumber: line + 1,
      endColumn: start + 1 + data[i + 2],
    };
    const text = model.getValueInRange(range);
    const offset = model.getOffsetAt({ lineNumber: line + 1, column: start + 1 });
    tokens.push({ type, text, offset });
  }
  return tokens;
};

const readSemanticTokens = async (
  monaco: typeof Monaco,
  features: ILanguageFeaturesService,
  model: Monaco.editor.ITextModel,
  signal: AbortSignal,
): Promise<SemanticToken[] | null> => {
  const [provider] = features.documentSemanticTokensProvider.ordered(model);
  if (provider == null) return null;
  const tokenSource = new monaco.CancellationTokenSource();
  signal.addEventListener("abort", () => tokenSource.cancel(), { once: true });
  try {
    const result = await provider.provideDocumentSemanticTokens(
      model,
      null,
      tokenSource.token,
    );
    if (result == null) return null;
    provider.releaseDocumentSemanticTokens(result.resultId);
    if (signal.aborted || !("data" in result)) return null;
    return decodeSemanticTokens(model, result.data, provider.getLegend().tokenTypes);
  } finally {
    tokenSource.dispose();
  }
};

// A read of a document that the user moves on from cancels its provider token, so only
// a live failure is worth reporting.
const reportSemanticTokens = async (
  featuresPromise: Promise<ILanguageFeaturesService | null>,
  monaco: typeof Monaco,
  model: Monaco.editor.ITextModel,
  signal: AbortSignal,
  onChange: RefObject<((tokens: SemanticToken[], text: string) => void) | undefined>,
): Promise<void> => {
  try {
    const features = await featuresPromise;
    if (features == null || signal.aborted) return;
    const text = model.getValue();
    const tokens = await readSemanticTokens(monaco, features, model, signal);
    if (tokens == null || signal.aborted || model.getValue() !== text) return;
    onChange.current?.(tokens, text);
  } catch (err) {
    if (!signal.aborted) console.error("failed to read semantic tokens", err);
  }
};

// useSemanticTokens reads no tokens on a change of text. A server can lex the new text
// but type its tokens from the last analysis, and it says the tokens changed only once
// it has analyzed the latest text.
const useSemanticTokens = (
  editor: Monaco.editor.IStandaloneCodeEditor | null,
  monaco: typeof Monaco | null,
  onChange: RefObject<((tokens: SemanticToken[], text: string) => void) | undefined>,
  enabled: boolean,
): void => {
  useEffect(() => {
    if (!enabled || editor == null || monaco == null) return;
    const featuresPromise = resolveLanguageFeatures();
    let abort: AbortController | null = null;
    const run = () => {
      abort?.abort();
      const ctrl = new AbortController();
      abort = ctrl;
      const model = editor.getModel();
      if (model == null) return;
      void reportSemanticTokens(featuresPromise, monaco, model, ctrl.signal, onChange);
    };
    const debounced = scheduler.debounce(run, SEMANTIC_TOKENS_DEBOUNCE);
    let disposed = false;
    let registryDispose: Monaco.IDisposable | null = null;
    let providerDisposes: Monaco.IDisposable[] = [];
    const watchProviders = (features: ILanguageFeaturesService): void => {
      providerDisposes.forEach((d) => d.dispose());
      const model = editor.getModel();
      if (model == null) return;
      providerDisposes = features.documentSemanticTokensProvider
        .ordered(model)
        .flatMap((provider) => provider.onDidChange?.(run) ?? []);
    };
    void featuresPromise.then((features) => {
      if (features == null || disposed) return;
      watchProviders(features);
      registryDispose = features.documentSemanticTokensProvider.onDidChange(() => {
        watchProviders(features);
        debounced();
      });
    });
    run();
    return () => {
      disposed = true;
      debounced.cancel();
      abort?.abort();
      registryDispose?.dispose();
      providerDisposes.forEach((d) => d.dispose());
    };
  }, [editor, monaco, enabled]);
};

const use = ({
  initialValue = "",
  onValueChange,
  onEdit,
  language,
  isBlock = false,
  isModule = false,
  resource,
  stored = false,
  scrollBeyondLastLine = false,
  plain = false,
  openContextMenu,
  extensions,
  placeholder,
  autoFocus = false,
  onSemanticTokensChange,
}: UseProps): UseReturn => {
  const containerRef = useRef<HTMLDivElement>(null);
  const editorRef = useRef<Monaco.editor.IStandaloneCodeEditor | null>(null);
  const autoFocusRef = useSyncedRef(autoFocus);
  const { sizes, typography } = Theming.use();
  const plainOptionsRef = useSyncedRef(
    plain
      ? {
          ...PLAIN_OPTIONS,
          fontFamily: typography.codeFamily,
          // Monaco's own size differs by operating system.
          fontSize: typography.small.size * sizes.base,
        }
      : null,
  );
  const placeholderRef = useSyncedRef(placeholder);
  const openContextMenuRef = useSyncedRef(openContextMenu);
  const onValueChangeRef = useSyncedRef(onValueChange);
  const onEditRef = useSyncedRef(onEdit);
  const suppressChange = useRef(false);
  const languageDef = useLanguage(language);
  const theme = useTheme(languageDef?.theme != null);
  const monaco = useMonaco();
  const resolvedExtensions = extensions ?? languageDef?.editorExtensions;
  const [editor, setEditor] = useState<Monaco.editor.IStandaloneCodeEditor | null>(
    null,
  );
  const cursorRenameable = useRenameAvailable(editor, monaco);
  const onSemanticTokensChangeRef = useSyncedRef(onSemanticTokensChange);
  useSemanticTokens(
    editor,
    monaco,
    onSemanticTokensChangeRef,
    onSemanticTokensChange != null,
  );

  const [customURI] = useState(() =>
    createCustomURI(isBlock, isModule, stored, resource),
  );

  useEffect(() => {
    if (containerRef.current == null) return;
    const container = containerRef.current;

    let model: Monaco.editor.ITextModel | null = null;
    if (customURI != null) {
      const uri = monaco.Uri.parse(customURI);
      model = monaco.editor.createModel(initialValue, language, uri);
    }

    const editor = monaco.editor.create(container, {
      value: customURI != null ? undefined : initialValue,
      model: model ?? undefined,
      language: customURI != null ? undefined : language,
      theme,
      ...ZERO_OPTIONS,
      ...plainOptionsRef.current,
      scrollBeyondLastLine,
    });
    editorRef.current = editor;
    setEditor(editor);

    const contentDispose = editor.onDidChangeModelContent((e) => {
      if (suppressChange.current) return;
      onValueChangeRef.current?.(editor.getValue());
      onEditRef.current?.(e.changes);
    });
    const contextMenuDispose = editor.onContextMenu((e) =>
      openContextMenuRef.current?.({
        clientX: e.event.posx,
        clientY: e.event.posy,
        preventDefault: () => e.event.preventDefault(),
        stopPropagation: () => e.event.stopPropagation(),
        target: container,
      }),
    );

    const builtins: EditorExtension[] = [];
    if (placeholderRef.current != null)
      builtins.push(renderPlaceholder(placeholderRef.current, monaco));
    if (autoFocusRef.current) builtins.push(focusNextFrame);
    if (plainOptionsRef.current != null) builtins.push(fitText);
    const extensionDisposables = [...(resolvedExtensions ?? []), ...builtins].map(
      (ext) => ext(editor),
    );

    return () => {
      contentDispose.dispose();
      contextMenuDispose.dispose();
      extensionDisposables.forEach((d) => d.dispose());
      editor.dispose();
      model?.dispose();
      setEditor(null);
    };
  }, [monaco, customURI, resolvedExtensions]);

  useEffect(() => {
    monaco.editor.setTheme(theme);
  }, [monaco, theme]);

  const handle: EditorHandle = {
    setValue: (next) => {
      const model = editorRef.current?.getModel();
      if (model == null) return;
      setValueSuppressed(model, next, suppressChange);
    },
  };

  return { containerRef, editorRef, cursorRenameable, handle };
};

// A first Escape leaves the editor, and a second reaches what holds it, such as a
// dialog.
const Blur = (): null => {
  Shortcut.useCommand(Shortcut.CANCEL_COMMAND, () => {
    const { activeElement } = document;
    if (activeElement instanceof HTMLElement) activeElement.blur();
  });
  return null;
};

export interface EditorProps
  extends Omit<Flex.BoxProps, "value" | "onChange" | "ref" | "resource">, UseProps {
  ref?: Ref<EditorHandle>;
  loading?: ReactNode;
  /** extraMenuItems are appended to the context menu, so a consumer can add
   * app-specific entries (e.g. "Reload Console"). */
  extraMenuItems?: ReactNode;
}

const MENU_EDITOR_ACTIONS: Record<string, string> = {
  cut: "editor.action.clipboardCutAction",
  copy: "editor.action.clipboardCopyAction",
  paste: "editor.action.clipboardPasteAction",
  rename: "editor.action.rename",
  format: "editor.action.formatDocument",
};

const EditorInternal = ({
  ref,
  initialValue,
  onEdit,
  onValueChange,
  className,
  language,
  isBlock,
  isModule,
  resource,
  stored,
  scrollBeyondLastLine,
  plain,
  extensions,
  placeholder,
  autoFocus,
  onSemanticTokensChange,
  background = 1,
  extraMenuItems,
  ...rest
}: Omit<EditorProps, "loading">) => {
  const { className: menuClassName, ...menuProps } = Menu.useContextMenu();
  const { containerRef, editorRef, cursorRenameable, handle } = use({
    initialValue,
    onEdit,
    onValueChange,
    language,
    isBlock,
    isModule,
    resource,
    stored,
    scrollBeyondLastLine,
    plain,
    openContextMenu: menuProps.open,
    extensions,
    placeholder,
    autoFocus,
    onSemanticTokensChange,
  });
  useImperativeHandle(ref, () => handle, [handle]);
  const dropProps = useDropChannels(editorRef);
  const { status } = Input.useItemStatus({}, rest.bordered);

  const createMenuAction = (key: string) => () => {
    const editor = editorRef.current;
    if (editor == null) return;
    editor.focus();
    const action = MENU_EDITOR_ACTIONS[key];
    editor.trigger("contextMenu", action, null);
  };

  const menuContent = () => {
    const editor = editorRef.current;
    const selection = editor?.getSelection();
    const hasSelection =
      selection != null &&
      (selection.startLineNumber !== selection.endLineNumber ||
        selection.startColumn !== selection.endColumn);

    return (
      <Menu.Menu gap="small">
        <Menu.Item
          itemKey="cut"
          shortcut={Shortcut.CUT_COMMAND}
          disabled={!hasSelection}
          onClick={createMenuAction("cut")}
        >
          <Icon.Cut />
          Cut
        </Menu.Item>
        <Menu.Item
          itemKey="copy"
          shortcut={Shortcut.COPY_COMMAND}
          disabled={!hasSelection}
          onClick={createMenuAction("copy")}
        >
          <Icon.Copy />
          Copy
        </Menu.Item>
        <Menu.Item
          itemKey="paste"
          shortcut={Shortcut.PASTE_COMMAND}
          onClick={createMenuAction("paste")}
        >
          <Icon.Paste />
          Paste
        </Menu.Item>
        {cursorRenameable && (
          <>
            <Menu.Divider />
            <Menu.Item
              itemKey="rename"
              shortcut={RENAME_COMMAND}
              onClick={createMenuAction("rename")}
            >
              <Icon.Rename />
              Rename
            </Menu.Item>
          </>
        )}
        <Menu.Divider />
        <Menu.Item
          itemKey="format"
          shortcut={FORMAT_COMMAND}
          onClick={createMenuAction("format")}
        >
          <Icon.TextAlign.Left />
          Format
        </Menu.Item>
        <Menu.Divider />
        {extraMenuItems}
      </Menu.Menu>
    );
  };

  const hasFocus = (): boolean =>
    containerRef.current?.contains(document.activeElement) === true;

  return (
    <Flex.Box
      y
      grow
      background={background}
      {...rest}
      {...dropProps}
      className={CSS.cls(
        className,
        CSS.B("editor"),
        plain && CSS.BM("editor", "plain"),
        status != null && CSS.BM("editor", status),
      )}
    >
      <Shortcut.Area active={hasFocus}>
        <Blur />
      </Shortcut.Area>
      {/* The palette runs these at any time. In the editor, Monaco owns their keys. */}
      <Shortcut.Area active keysActive={hasFocus}>
        {cursorRenameable && (
          <Shortcut.Handler
            command={RENAME_COMMAND}
            onRun={createMenuAction("rename")}
          />
        )}
        <Shortcut.Handler command={FORMAT_COMMAND} onRun={createMenuAction("format")} />
      </Shortcut.Area>
      <Menu.ContextMenu
        className={CSS.cls(CSS.BE("editor", "context-menu"), className)}
        menu={menuContent}
        {...menuProps}
      >
        <Flex.Box
          ref={containerRef}
          full
          role="textbox"
          className={CSS.BE("editor", "text")}
        />
      </Menu.ContextMenu>
    </Flex.Box>
  );
};

// An editor always occupies a region with room for the orbital, and the Monaco
// runtime is a heavy first load.
const LOADING = (
  <Status.Loading>
    <Status.Orbital />
  </Status.Loading>
);

/** Editor is a Monaco-backed code editor. It suspends while the Monaco runtime
 * initializes on first use, rendering `loading` until ready, and surfaces an
 * initialization failure to the boundary it provides. */
export const Editor = ({ loading = LOADING, ...props }: EditorProps) => {
  const retry = useRetry();
  return (
    <Errors.SuspenseBoundary loading={loading} onReset={retry}>
      <EditorInternal {...props} />
    </Errors.SuspenseBoundary>
  );
};
