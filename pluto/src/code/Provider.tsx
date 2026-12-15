// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { IKeybindingService } from "@codingame/monaco-vscode-api/services";
import type * as monacoT from "@codingame/monaco-vscode-editor-api";
import { resource, type status } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { errors, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  use,
  useEffect,
  useRef,
  useState,
} from "react";

import { type Language, registerLanguage } from "@/code/language";
import { useLanguageServer } from "@/code/lsp";
import { resolveKeybindings, usePageKeys } from "@/code/pageKeys";
import { useTheme } from "@/code/theme";
import { Synnax } from "@/synnax";

export type * as Monaco from "@codingame/monaco-vscode-editor-api";

type Monaco = typeof monacoT;

const WORKER_LOADERS: Partial<Record<string, () => Worker>> = {
  editorWorkerService: () =>
    new Worker(
      new URL(
        "@codingame/monaco-vscode-editor-api/esm/vs/editor/editor.worker.js",
        import.meta.url,
      ),
      { type: "module" },
    ),
  TextMateWorker: () =>
    new Worker(
      new URL(
        "@codingame/monaco-vscode-textmate-service-override/worker",
        import.meta.url,
      ),
      { type: "module" },
    ),
};

const getWorker = (_: string, label: string) => {
  const workerFactory = WORKER_LOADERS[label];
  if (workerFactory != null) return workerFactory();
  throw new Error(`Worker ${label} not found`);
};

let initPromise: Promise<Monaco> | null = null;

/** initializeMonaco performs the one-time, ordered bootstrap of the monaco-vscode-api
 * runtime and registers the given languages. It is memoized: monaco-vscode-api can only
 * be initialized once per page, so every caller shares a single promise. After a
 * failure, the next call runs only the steps that did not finish. */
const initializeMonaco = async (
  languages: Language[],
  openLink?: (url: string) => void,
): Promise<Monaco> => {
  initPromise ??= doInitialize(languages, openLink);
  try {
    return await initPromise;
  } catch (e) {
    initPromise = null;
    throw errors.fromUnknown(e);
  }
};

// Each step is kept on its own, so a retry after a failure does not run initialize()
// or register a language a second time.
let startPromise: Promise<void> | null = null;
const registered = new Map<string, Promise<void>>();

const startRuntime = async (): Promise<void> => {
  const start = (startPromise ??= doStartRuntime());
  try {
    await start;
  } catch (e) {
    if (startPromise === start) startPromise = null;
    throw errors.fromUnknown(e);
  }
};

const registerLanguageOnce = async (language: Language): Promise<void> => {
  let register = registered.get(language.name);
  if (register == null) {
    register = registerLanguage(language);
    registered.set(language.name, register);
  }
  try {
    await register;
  } catch (e) {
    if (registered.get(language.name) === register) registered.delete(language.name);
    throw errors.fromUnknown(e);
  }
};

const doStartRuntime = async (): Promise<void> => {
  self.MonacoEnvironment = { getWorker };
  // Everything in this batch must load BEFORE initialize(). In particular importing
  // vscode/localExtensionHost registers the participant that publishes the default
  // vscode api during initialize(); deferring it past initialize() leaves the api
  // permanently unavailable (the LSP client and token theming both depend on it).
  const [
    ,
    { initialize, LogLevel },
    { default: getTextMateServiceOverride },
    { default: getThemeServiceOverride },
    { default: getLanguagesServiceOverride },
  ] = await Promise.all([
    import("@codingame/monaco-vscode-theme-defaults-default-extension"),
    import("@codingame/monaco-vscode-api"),
    import("@codingame/monaco-vscode-textmate-service-override"),
    import("@codingame/monaco-vscode-theme-service-override"),
    import("@codingame/monaco-vscode-languages-service-override"),
    import("@codingame/monaco-vscode-extension-api/localExtensionHost"),
  ]);
  await initialize(
    {
      ...getTextMateServiceOverride(),
      ...getThemeServiceOverride(),
      ...getLanguagesServiceOverride(),
    },
    undefined,
    {
      // Monaco shows its own prompt before it opens a link to a domain it does not
      // trust.
      additionalTrustedDomains: ["*"],
      developmentOptions: { logLevel: LogLevel.Warning },
    },
  );
};

const doInitialize = async (
  languages: Language[],
  openLink?: (url: string) => void,
): Promise<Monaco> => {
  await startRuntime();
  const monaco = await import("@codingame/monaco-vscode-editor-api");
  for (const language of languages) await registerLanguageOnce(language);
  // Monaco asks a registered opener first for every link, so only web links stop here.
  if (openLink != null)
    monaco.editor.registerLinkOpener({
      open: (resource) => {
        if (resource.scheme !== "http" && resource.scheme !== "https") return false;
        openLink(resource.toString(true));
        return true;
      },
    });
  return monaco;
};

/** Reveals keeps the range that the editor of a stored record shows once it opens. */
export interface Reveals {
  /** Keeps the range for an editor of the record that opens soon. */
  defer: (id: resource.ID, range: monacoT.IRange) => void;
  /** Removes the range kept for the record, and returns it unless it is too old. */
  take: (id: resource.ID) => monacoT.IRange | undefined;
}

// A tab that never opens leaves its range, so a range is good only for this long.
const REVEAL_LIMIT = TimeSpan.seconds(5);

interface Reveal {
  range: monacoT.IRange;
  kept: TimeStamp;
}

interface ContextValue {
  ensure: () => Promise<Monaco>;
  preload: () => Promise<Monaco>;
  getLanguage: (name: string) => Language | undefined;
  retry: () => void;
  reveals: Reveals;
}

// One rejected promise, not one per call: use() re-renders on an uncached promise, so a
// fresh rejection each time livelocks the boundary instead of settling it.
const NOT_MOUNTED: Promise<Monaco> = Promise.reject(
  new Error("Code.Provider is not mounted"),
);
// Standard sentinel-rejection pattern: the no-op catch marks the rejection handled so
// importing this module does not fire unhandledrejection. use() still throws it.
NOT_MOUNTED.catch(() => {});

const ZERO_CONTEXT_VALUE: ContextValue = {
  ensure: () => NOT_MOUNTED,
  preload: () => NOT_MOUNTED,
  getLanguage: () => undefined,
  retry: () => {},
  reveals: { defer: () => {}, take: () => undefined },
};

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: ZERO_CONTEXT_VALUE,
  displayName: "Code.Context",
});

const EMPTY_LANGUAGES: Language[] = [];

export interface ProviderProps extends PropsWithChildren {
  languages?: Language[];
  /** openLink opens a web link that the user selects in an editor. A rejection shows as
   * a status. Without it, Monaco opens the link with window.open. Read when Monaco
   * initializes. */
  openLink?: (url: string) => Promise<void>;
}

/** Provider makes the Monaco runtime available to descendant editors. It performs no
 * work on mount: monaco initializes on usePreload or on the first editor demand (the
 * first suspending useMonaco call). Languages with a languageServer get a reconnecting
 * client once an editor demands monaco. */
export const Provider = ({
  children,
  languages = EMPTY_LANGUAGES,
  openLink,
}: ProviderProps): ReactElement => {
  const [monaco, setMonaco] = useState<Monaco | null>(null);
  const [keybindings, setKeybindings] = useState<IKeybindingService | null>(null);
  const initRef = useRef<Promise<Monaco> | null>(null);
  const failedRef = useRef(false);
  const revealsRef = useRef(new Map<string, Reveal>());
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  const handleLink =
    openLink == null
      ? undefined
      : (url: string) =>
          handleError(async () => await openLink(url), "Failed to open link");

  const ensure = (): Promise<Monaco> => {
    if (initRef.current == null)
      initRef.current = (async () => {
        try {
          const m = await initializeMonaco(languages, handleLink);
          // Set before an editor can exist, so the page keys reach the page from its
          // first key press.
          setKeybindings(await resolveKeybindings());
          setMonaco(m);
          return m;
        } catch (e) {
          failedRef.current = true;
          throw errors.fromUnknown(e);
        }
      })();
    return initRef.current;
  };

  // use() needs the same rejected promise until a boundary catches it, so only a
  // boundary reset drops a failed start.
  const retry = (): void => {
    if (!failedRef.current) return;
    failedRef.current = false;
    initRef.current = null;
  };

  // Leaves monaco unset, so the language servers wait for the first editor.
  const preload = (): Promise<Monaco> => initializeMonaco(languages, handleLink);

  const languageMap = new Map(languages.map((l) => [l.name, l]));
  const getLanguage = (name: string) => languageMap.get(name);

  const reveals: Reveals = {
    defer: (id, range) =>
      void revealsRef.current.set(resource.idToString(id), {
        range,
        kept: TimeStamp.now(),
      }),
    take: (id) => {
      const key = resource.idToString(id);
      const reveal = revealsRef.current.get(key);
      revealsRef.current.delete(key);
      if (reveal == null || TimeStamp.since(reveal.kept).greaterThan(REVEAL_LIMIT))
        return undefined;
      return reveal.range;
    },
  };

  const value: ContextValue = { ensure, preload, getLanguage, retry, reveals };

  usePageKeys(monaco, keybindings);

  const handleStatus = (stat: status.Status) => {
    if (stat.variant === "error" || stat.variant === "warning") addStatus(stat);
  };

  return (
    <Context value={value}>
      {languages.map((language) =>
        language.languageServer == null ? null : (
          <LanguageServerRunner
            key={language.name}
            monaco={monaco}
            language={language}
            onStatus={handleStatus}
          />
        ),
      )}
      {children}
    </Context>
  );
};

interface LanguageServerRunnerProps {
  monaco: Monaco | null;
  language: Language;
  onStatus: (s: status.Status) => void;
}

const LanguageServerRunner = ({
  monaco,
  language,
  onStatus,
}: LanguageServerRunnerProps): null => {
  const client = Synnax.use();
  useLanguageServer({
    monaco,
    client,
    languageID: language.name,
    open: language.languageServer!,
    readResource: language.readResource,
    onStatus,
  });
  return null;
};

/** useMonaco returns the initialized Monaco runtime, suspending until it is ready and
 * triggering its lazy initialization on first use. It throws to the nearest error
 * boundary if initialization fails. */
export const useMonaco = (): Monaco => use(useContext().ensure());

/** useRetry returns a function that makes the next useMonaco call start Monaco again
 * when its last start failed. Call it when the error boundary of a useMonaco caller
 * resets. */
export const useRetry = (): (() => void) => useContext().retry;

/** useReveals returns the ranges that the provider's editors show once they open. */
export const useReveals = (): Reveals => useContext().reveals;

// The longest usePreload waits for an idle moment. WebKit has no idle callbacks, so
// there it always waits this long.
const PRELOAD_DELAY = TimeSpan.seconds(2).milliseconds;

/**
 * usePreload loads the Monaco runtime once the page is idle after mount, so the first
 * editor opens without waiting for it. Language servers still connect only when an
 * editor opens. Each window that calls it loads its own runtime.
 */
export const usePreload = (): void => {
  const { preload } = useContext();
  useEffect(() => {
    // The first editor retries a failed preload and shows its error.
    const start = () => void preload().catch(() => {});
    if (typeof requestIdleCallback === "undefined") {
      const timeout = setTimeout(start, PRELOAD_DELAY);
      return () => clearTimeout(timeout);
    }
    const handle = requestIdleCallback(start, { timeout: PRELOAD_DELAY });
    return () => cancelIdleCallback(handle);
  }, [preload]);
};

/** useLanguage returns the registered Language descriptor for the given id, or
 * undefined if none is registered. */
export const useLanguage = (name: string): Language | undefined =>
  useContext().getLanguage(name);

/**
 * Colors code the way an editor of its language colors it. It loads Monaco when needed,
 * but starts no language server.
 * @returns the colored code as HTML, or undefined until Monaco colors it.
 */
export const useColorized = (code: string, language: string): string | undefined => {
  const { preload } = useContext();
  const languageDef = useLanguage(language);
  const theme = useTheme(languageDef?.theme != null);
  const [html, setHTML] = useState<string>();
  useAsyncEffect(
    async (signal) => {
      const monaco = await preload();
      // Monaco keeps one theme for every editor and colored block.
      monaco.editor.setTheme(theme);
      const colored = await monaco.editor.colorize(code, language, {});
      if (!signal.aborted) setHTML(colored);
    },
    [preload, code, language, theme],
  );
  return html;
};
