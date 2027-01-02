// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/code/Editor.css";

import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import {
  computed,
  renderThemed,
  resolve,
  selectedByTripleClick,
} from "@synnaxlabs/lyra/styletest";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";
import { cleanup } from "vitest-browser-react";

import { Code } from "@/code";
import { CSS } from "@/css";

const CODE = "const pressure = 1;";

// Monaco loads its whole runtime on the first editor of the page.
const MONACO_TIMEOUT = 60_000;

type MarkerCode = Code.Monaco.editor.IMarkerData["code"];

// Monaco takes the opener of the first provider of the page, so every editor gets it.
const openLink = vi.fn(async (_: string) => {});

type Bindings = Record<string, string[]>;

interface MountedEditor {
  editor: Code.Monaco.editor.IStandaloneCodeEditor;
  /** Renders the editor again under a shortcut provider with the bindings. */
  rebind: (bindings: Bindings) => Promise<void>;
}

/**
 * Renders a real editor, under a shortcut provider when bindings are given, and
 * resolves once Monaco has created it.
 */
const mountEditor = async (
  props: Partial<Code.EditorProps> = {},
  bindings?: Bindings,
): Promise<MountedEditor> => {
  let editor: Code.Monaco.editor.IStandaloneCodeEditor | undefined;
  const capture: Code.EditorExtension = (e) => {
    editor = e;
    return { dispose: () => {} };
  };
  // New extensions create a new editor, so every render passes the same ones.
  const extensions = [capture];
  const element = (b?: Bindings): ReactElement => {
    const code = (
      <Code.Provider openLink={openLink}>
        <Code.Editor
          language="plaintext"
          initialValue={CODE}
          extensions={extensions}
          style={{ width: 600, height: 300 }}
          {...props}
        />
      </Code.Provider>
    );
    return b == null ? (
      code
    ) : (
      <Shortcut.Provider bindings={b}>{code}</Shortcut.Provider>
    );
  };
  const { rerender } = await renderThemed(element(bindings));
  await expect.poll(() => editor, { timeout: MONACO_TIMEOUT }).toBeDefined();
  if (editor == null) throw new Error("editor was not created");
  return { editor, rebind: async (b) => await rerender(element(b)) };
};

/** Renders a real editor and resolves once Monaco has created it. */
const renderEditor = async (
  props: Partial<Code.EditorProps> = {},
): Promise<Code.Monaco.editor.IStandaloneCodeEditor> =>
  (await mountEditor(props)).editor;

const codeLine = (): Element => {
  const line = document.querySelector(".monaco-editor .view-line > span");
  if (line == null) throw new Error("editor shows no code");
  return line;
};

const openMenu = async (): Promise<void> => {
  await expect
    .poll(() => document.querySelector(".monaco-editor .view-line > span"))
    .not.toBeNull();
  await userEvent.click(codeLine(), { button: "right" });
};

const item = (name: string): Locator => page.getByRole("menuitem", { name });

const SELECT_ALL = {
  startLineNumber: 1,
  startColumn: 1,
  endLineNumber: 1,
  endColumn: CODE.length + 1,
};

/** Registers a rename provider and re-checks rename at the cursor. */
const registerRename = async (
  editor: Code.Monaco.editor.IStandaloneCodeEditor,
  resolveRenameLocation: Code.Monaco.languages.RenameProvider["resolveRenameLocation"],
): Promise<Code.Monaco.IDisposable> => {
  const monaco = await import("@codingame/monaco-vscode-editor-api");
  const registration = monaco.languages.registerRenameProvider("plaintext", {
    provideRenameEdits: () => ({ edits: [] }),
    resolveRenameLocation,
  });
  editor.setPosition({ lineNumber: 1, column: 2 });
  return registration;
};

/** @returns a real editor that has a marker of each severity on its one line. */
const renderMarkers = async (
  severities: (keyof typeof Code.Monaco.MarkerSeverity)[],
  code?: MarkerCode,
): Promise<Code.Monaco.editor.IStandaloneCodeEditor> => {
  const editor = await renderEditor();
  const model = editor.getModel();
  if (model == null) throw new Error("editor has no model");
  const monaco = await import("@codingame/monaco-vscode-editor-api");
  monaco.editor.setModelMarkers(
    model,
    "spec",
    severities.map((severity) => ({
      severity: monaco.MarkerSeverity[severity],
      message: "experimental",
      source: "arc-analyzer",
      code,
      startLineNumber: 1,
      startColumn: 1,
      endLineNumber: 1,
      endColumn: CODE.length + 1,
    })),
  );
  return editor;
};

/** @returns a real editor that has a warning of the code on its one line. */
const renderWarning = async (
  code?: MarkerCode,
): Promise<Code.Monaco.editor.IStandaloneCodeEditor> =>
  await renderMarkers(["Warning"], code);

/** @returns the code that links to a page, as a diagnostic of the Arc LSP has it. */
const linkedCode = async (): Promise<MarkerCode> => {
  const { Uri } = await import("@codingame/monaco-vscode-editor-api");
  return { value: "W2000", target: Uri.parse("https://example.com/w2000") };
};

/** @returns the marker row of the hover that opens on the code of a real editor. */
const hoverCode = async (): Promise<Element> => {
  const text = () => document.querySelector(".monaco-editor .view-line > span");
  await expect.poll(text).not.toBeNull();
  await userEvent.hover(text() as Element);
  const row = () => document.querySelector(".monaco-hover .marker.hover-contents");
  await expect.poll(row, { timeout: 5000 }).not.toBeNull();
  return row() as Element;
};

/** @returns the marker row of the hover that a real editor opens on a warning. */
const hoverWarning = async (code?: MarkerCode): Promise<Element> => {
  await renderWarning(code);
  return await hoverCode();
};

/** @returns the message of the "View Problem" widget of a warning that has a link. */
const viewProblem = async (): Promise<Element> => {
  const editor = await renderWarning(await linkedCode());
  await editor.getAction("editor.action.marker.next")?.run();
  const message = () =>
    document.querySelector(".marker-widget .descriptioncontainer .message");
  await expect.poll(message, { timeout: 5000 }).not.toBeNull();
  return message() as Element;
};

/** Gives each marker a quick fix of the title until the test finishes. */
const registerQuickFix = async (title: string): Promise<void> => {
  const monaco = await import("@codingame/monaco-vscode-editor-api");
  const registration = monaco.languages.registerCodeActionProvider("plaintext", {
    provideCodeActions: (_, __, { markers }) => ({
      actions: [{ title, kind: "quickfix", diagnostics: markers, edit: { edits: [] } }],
      dispose: () => {},
    }),
  });
  onTestFinished(() => registration.dispose());
};

/** @returns the action of the name in the hover that a real editor opens on a fix. */
const hoverAction = async (name: string): Promise<Element> => {
  const action = () =>
    Array.from(
      document.querySelectorAll(".monaco-hover .status-bar .actions > div"),
    ).find((e) => e.textContent.includes(name));
  await expect.poll(action, { timeout: 5000 }).toBeDefined();
  return action() as Element;
};

/** @returns the title of the fix that the quick fix menu of a real editor shows. */
const quickFixTitle = async (title: string): Promise<Element> => {
  const editor = await renderWarning();
  await registerQuickFix(title);
  // Monaco measures the row with its icon, so the icon font must load first.
  await document.fonts.load("12px codicon");
  editor.focus();
  const shown = () =>
    document.querySelector(".action-widget .monaco-list-row.action .title");
  await expect
    .poll(
      () => {
        if (shown() == null) editor.trigger("spec", "editor.action.quickFix", null);
        return shown();
      },
      { timeout: 10_000, interval: 1000 },
    )
    .not.toBeNull();
  // WebKit keeps the menu open after the editor unmounts, and the open menu takes
  // Mod+Enter in the next editor.
  onTestFinished(async () => {
    await userEvent.keyboard("{Escape}");
    await expect.poll(shown).toBeNull();
  });
  return shown() as Element;
};

const expectColors = (row: Element, token: string): void => {
  expect(computed(row, "background-color")).toEqual(
    resolve(`var(--pluto-${token}-z-10)`, "background-color"),
  );
  expect(computed(row, "border-top-color")).toEqual(
    resolve(`var(--pluto-${token}-z-70)`, "border-top-color"),
  );
};

describe("Editor", () => {
  beforeEach(() => {
    openLink.mockClear();
  });

  // Monaco's parts that set no user-select of their own inherit it from the editor.
  it("should let a user select code under a body with selection off", async () => {
    const { getByText } = await renderThemed(
      <div className={CSS.B("editor")}>
        <div>{CODE}</div>
      </div>,
    );
    expect(await selectedByTripleClick(getByText(CODE).element())).toContain(CODE);
  });

  describe("plain", { timeout: MONACO_TIMEOUT }, () => {
    const frame = (): Element => {
      const el = document.querySelector(`.${CSS.B("editor")}`);
      if (el == null) throw new Error("no editor frame");
      return el;
    };

    /** Renders an editor and resolves once Monaco draws its code. */
    const renderDrawn = async (props: Partial<Code.EditorProps>): Promise<void> => {
      await renderEditor({ bordered: true, ...props });
      await expect
        .poll(() => document.querySelector(".monaco-editor .view-line > span"))
        .not.toBeNull();
    };

    /** @returns the distance of the code from the left and the top of the frame. */
    const inset = (): { left: number; top: number } => {
      const [code, box] = [codeLine(), frame()].map((e) => e.getBoundingClientRect());
      return { left: code.left - box.left, top: code.top - box.top };
    };

    const lineNumbers = (): string[] =>
      Array.from(
        document.querySelectorAll(".monaco-editor .line-numbers"),
        (e) => e.textContent,
      );

    it("should show line numbers and a fold column only when it is off", async () => {
      await renderDrawn({ plain: false });
      await expect.poll(lineNumbers).toEqual(["1"]);
      const numbered = inset();
      await cleanup();
      await renderDrawn({ plain: true });
      expect(lineNumbers().join("")).toBe("");
      expect(inset().left).toBeLessThan(numbered.left);
    });

    it("should draw the code in the typeface and size of a code preview", async () => {
      await renderDrawn({ plain: true });
      expect(computed(codeLine(), "font-family")).toContain(
        resolve("var(--pluto-code-font-family)", "font-family").split(",")[0],
      );
      expect(computed(codeLine(), "font-size")).toBe(
        resolve("var(--pluto-small-size)", "font-size"),
      );
    });

    it("should start the code at the padding of the frame, with no column beside it", async () => {
      await renderDrawn({ plain: true });
      const side = (edge: "left" | "top"): number =>
        parseFloat(computed(frame(), `padding-${edge}`)) +
        parseFloat(computed(frame(), `border-${edge}-width`));
      expect(inset().left).toBeCloseTo(side("left"), 0);
      expect(inset().top).toBeCloseTo(side("top"), 0);
      expect(side("left")).toBeGreaterThan(side("top"));
    });

    const viewLines = (): number =>
      document.querySelectorAll(".monaco-editor .view-line").length;

    it("should wrap a long line and grow with its text", async () => {
      const { editor } = await mountEditor({
        plain: true,
        bordered: true,
        initialValue: "1 + ".repeat(60),
        style: { width: 300 },
      });
      await expect.poll(viewLines).toBeGreaterThan(1);
      const wrapped = frame().getBoundingClientRect().height;
      const { height } = codeLine().getBoundingClientRect();
      expect(editor.getScrollHeight()).toBe(editor.getLayoutInfo().height);
      editor.getModel()?.setValue("1");
      await expect.poll(viewLines).toBe(1);
      await expect
        .poll(() => frame().getBoundingClientRect().height)
        .toBeLessThan(wrapped - height);
    });

    it("should take the focus on a click below the text of a taller box", async () => {
      await renderDrawn({ plain: true, style: { minHeight: 200 } });
      const { left, bottom } = frame().getBoundingClientRect();
      const below = document.elementFromPoint(left + 40, bottom - 40);
      if (below == null) throw new Error("nothing below the text");
      await userEvent.click(below, { position: { x: 20, y: 80 } });
      await expect
        .poll(() => document.querySelector(".monaco-editor.focused"))
        .not.toBeNull();
    });

    it.each([true, false])(
      "should keep the code in its place when it takes the focus, with plain %s",
      async (plain) => {
        await renderDrawn({ plain });
        const idle = inset();
        await userEvent.click(codeLine());
        await expect
          .poll(() => computed(frame(), "border-top-color"))
          .toBe(resolve("var(--pluto-primary-z)"));
        expect(inset().left).toBeCloseTo(idle.left, 1);
        expect(inset().top).toBeCloseTo(idle.top, 1);
      },
    );
  });

  describe("beside an editor with other options", { timeout: MONACO_TIMEOUT }, () => {
    type Editor = Code.Monaco.editor.IStandaloneCodeEditor;

    /** @returns what an editor shows that depends on the plain option. */
    const look = (editor: Editor) => {
      const { lineNumbersWidth, decorationsWidth, glyphMarginWidth } =
        editor.getLayoutInfo();
      const root = editor.getContainerDomNode();
      const line = root.querySelector(".view-line > span");
      return {
        lineNumbers: Array.from(
          root.querySelectorAll(".line-numbers"),
          (e) => e.textContent,
        ),
        lineNumbersWidth,
        decorationsWidth,
        glyphMarginWidth,
        fontSize: line == null ? null : computed(line, "font-size"),
        fontFamily: line == null ? null : computed(line, "font-family"),
        wordWrap: editor.getRawOptions().wordWrap,
      };
    };

    const drawn = async (editor: Editor): Promise<void> =>
      await expect.poll(() => look(editor).fontSize).not.toBeNull();

    it.each([true, false])("should keep its look, with plain %s", async (plain) => {
      const editor = await renderEditor({ plain });
      await drawn(editor);
      const before = look(editor);
      expect(before.lineNumbers.join("")).toBe(plain ? "" : "1");
      const other = await renderEditor({ plain: !plain });
      await drawn(other);
      expect(look(other)).not.toEqual(before);
      expect(look(editor)).toEqual(before);
      await cleanup();
      const next = await renderEditor({ plain });
      await drawn(next);
      expect(look(next)).toEqual(before);
    });

    it("should keep bracket pairs in one color", async () => {
      await renderEditor({ plain: true });
      const editor = await renderEditor({ plain: false });
      expect(editor.getModel()?.getOptions().bracketPairColorizationOptions).toEqual(
        expect.objectContaining({ enabled: false }),
      );
    });
  });

  it.each(["error", "warning"] as const)(
    "should show the %s of its field on its border, except while focused",
    async (status) => {
      await renderThemed(
        <Input.Item label="Expression" status={status} helpText="Bad">
          <Code.Provider openLink={openLink}>
            <Code.Editor
              language="plaintext"
              initialValue={CODE}
              style={{ width: 600, height: 300 }}
              bordered
            />
          </Code.Provider>
        </Input.Item>,
      );
      await expect
        .poll(() => document.querySelector(".monaco-editor .view-line > span"), {
          timeout: MONACO_TIMEOUT,
        })
        .not.toBeNull();
      const frame = document.querySelector(`.${CSS.B("editor")}`)!;
      const marked = resolve(`var(--pluto-${status}-z)`);
      expect(computed(frame, "border-top-color")).toBe(marked);
      await userEvent.click(codeLine());
      await expect
        .poll(() => computed(frame, "border-top-color"))
        .toBe(resolve("var(--pluto-primary-z)"));
      expect(computed(frame, "outline-style")).toBe("none");
      (document.activeElement as HTMLElement).blur();
      await expect.poll(() => computed(frame, "border-top-color")).toBe(marked);
    },
  );

  describe("hover severity", () => {
    it(
      "should color the hover of a warning that has a code as a warning",
      async () => expectColors(await hoverWarning("W2000"), "warning"),
      MONACO_TIMEOUT,
    );

    it(
      "should color the hover of a warning that has a linked code as a warning",
      async () => expectColors(await hoverWarning(await linkedCode()), "warning"),
      MONACO_TIMEOUT,
    );

    it(
      "should color the hover of a warning that has no code as a warning",
      async () => expectColors(await hoverWarning(), "warning"),
      MONACO_TIMEOUT,
    );

    it(
      "should color the hover of an error as an error",
      async () => {
        await renderMarkers(["Error"]);
        expectColors(await hoverCode(), "error");
      },
      MONACO_TIMEOUT,
    );

    it(
      "should color the hover of an info marker as info",
      async () => {
        await renderMarkers(["Info"]);
        expectColors(await hoverCode(), "primary");
      },
      MONACO_TIMEOUT,
    );

    it(
      "should color each row of a warning and an error as an error",
      async () => {
        await renderMarkers(["Warning", "Error"]);
        await hoverCode();
        const rows = document.querySelectorAll(".monaco-hover .marker.hover-contents");
        expect(rows).toHaveLength(2);
        for (const row of rows) expectColors(row, "error");
      },
      MONACO_TIMEOUT,
    );
  });

  describe("hover code", () => {
    it(
      "should hide the source and the linked code",
      async () => {
        const row = await hoverWarning(await linkedCode());
        const link = row.querySelector("a.code-link");
        expect(link).not.toBeNull();
        expect(computed(link?.parentElement as Element, "display")).toEqual("none");
      },
      MONACO_TIMEOUT,
    );
  });

  describe("keys", () => {
    // Monaco reads Mod as Cmd on macOS and as Ctrl elsewhere.
    const MOD = navigator.userAgent.includes("Macintosh") ? "Meta" : "Control";

    // Keys of the page around the editor. Monaco binds Mod+P and Mod+Shift+P to
    // workbench commands.
    const PAGE_BINDINGS: Bindings = { search: ["Mod+P"], commands: ["Mod+Shift+P"] };

    /** @returns the key downs of the code that the window sees while keys are typed. */
    const recordKeyDowns = async (
      editor: Code.Monaco.editor.IStandaloneCodeEditor,
      keys: string,
      code: string,
    ): Promise<KeyboardEvent[]> => {
      editor.focus();
      const seen: KeyboardEvent[] = [];
      const record = (e: KeyboardEvent): void => {
        if (e.code === code) seen.push(e);
      };
      window.addEventListener("keydown", record);
      onTestFinished(() => window.removeEventListener("keydown", record));
      await userEvent.keyboard(keys);
      window.removeEventListener("keydown", record);
      return seen;
    };

    const keyDowns = async (
      keys: string,
      code: string,
      bindings: Bindings = PAGE_BINDINGS,
    ): Promise<KeyboardEvent[]> => {
      const { editor } = await mountEditor({}, bindings);
      return await recordKeyDowns(editor, keys, code);
    };

    it.each([
      ["p", "p", "KeyP"],
      ["Shift+P", "{Shift>}p{/Shift}", "KeyP"],
      ["s", "s", "KeyS"],
      ["=", "=", "Equal"],
    ])(
      "should send Mod+%s to the window once",
      async (_, keys, code) => {
        expect(await keyDowns(`{${MOD}>}${keys}{/${MOD}}`, code)).toHaveLength(1);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should send the repeats of a held Mod+P to the window as repeats",
      async () => {
        const seen = await keyDowns(`{${MOD}>}{p>3}{/p}{/${MOD}}`, "KeyP");
        expect(seen.map((e) => e.repeat)).toEqual([false, true, true]);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should send a key that a person changes to the window",
      async () => {
        const { editor, rebind } = await mountEditor({}, PAGE_BINDINGS);
        await rebind({ search: ["Mod+Shift+O"] });
        const changed = await recordKeyDowns(
          editor,
          `{${MOD}>}{Shift>}o{/Shift}{/${MOD}}`,
          "KeyO",
        );
        expect(changed).toHaveLength(1);
        const old = await recordKeyDowns(editor, `{${MOD}>}p{/${MOD}}`, "KeyP");
        expect(old).toHaveLength(0);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should keep a page key that the editing of the editor binds",
      async () => {
        const seen = await keyDowns(`{${MOD}>}/{/${MOD}}`, "Slash", {
          sheet: ["Mod+/"],
        });
        expect(seen).toHaveLength(0);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should keep a key the editor binds from the window",
      async () => expect(await keyDowns("{Tab}", "Tab")).toHaveLength(0),
      MONACO_TIMEOUT,
    );

    it(
      "should give Mod+Enter to the page around the editor",
      async () => {
        const { editor } = await mountEditor({}, PAGE_BINDINGS);
        const reached = vi.fn();
        window.addEventListener("keydown", reached);
        onTestFinished(() => window.removeEventListener("keydown", reached));
        editor.focus();
        await userEvent.keyboard(`{${MOD}>}{Enter}{/${MOD}}`);
        expect(reached).toHaveBeenCalledWith(expect.objectContaining({ key: "Enter" }));
        expect(editor.getValue()).toBe(CODE);
      },
      MONACO_TIMEOUT,
    );
  });

  describe("view problem", () => {
    it(
      "should show the linked code before the message",
      async () => {
        const message = await viewProblem();
        const details = message.querySelector(".details");
        if (details?.parentElement?.firstChild == null)
          throw new Error("widget has no code");
        const text = document.createRange();
        text.selectNodeContents(details.parentElement.firstChild);
        expect(details.getBoundingClientRect().right).toBeLessThanOrEqual(
          text.getBoundingClientRect().left,
        );
      },
      MONACO_TIMEOUT,
    );

    it(
      "should hide the source",
      async () => {
        const source = (await viewProblem()).querySelector(".source");
        if (source == null) throw new Error("widget has no source");
        expect(computed(source, "display")).toEqual("none");
      },
      MONACO_TIMEOUT,
    );

    it(
      "should show the linked code with no parentheses and no underline",
      async () => {
        const link = (await viewProblem()).querySelector("a.code-link");
        if (link?.firstElementChild == null) throw new Error("widget has no link");
        expect(getComputedStyle(link, "::before").content).toEqual("none");
        expect(getComputedStyle(link, "::after").content).toEqual("none");
        expect(computed(link, "text-decoration-line")).toEqual("none");
        expect(computed(link.firstElementChild, "text-decoration-line")).toEqual(
          "none",
        );
      },
      MONACO_TIMEOUT,
    );

    it(
      "should open the page of the linked code when the user clicks it",
      async () => {
        const link = (await viewProblem()).querySelector("a.code-link");
        if (link == null) throw new Error("widget has no link");
        await userEvent.click(link);
        await expect
          .poll(() => openLink)
          .toHaveBeenCalledExactlyOnceWith("https://example.com/w2000");
      },
      MONACO_TIMEOUT,
    );
  });

  describe("hover actions", () => {
    it(
      "should show Quick Fix before View Problem",
      async () => {
        await renderWarning();
        await registerQuickFix("Remove value");
        await hoverCode();
        const quickFix = await hoverAction("Quick Fix");
        const viewProblem = await hoverAction("View Problem");
        expect(quickFix.getBoundingClientRect().right).toBeLessThanOrEqual(
          viewProblem.getBoundingClientRect().left,
        );
      },
      MONACO_TIMEOUT,
    );
  });

  describe("quick fix menu", () => {
    it(
      "should show a long title in full",
      async () => {
        const title = await quickFixTitle('Change to `"pressure is high" -> log`');
        const text = document.createRange();
        text.selectNodeContents(title);
        expect(title.getBoundingClientRect().width).toBeGreaterThanOrEqual(
          text.getBoundingClientRect().width,
        );
      },
      MONACO_TIMEOUT,
    );
  });

  describe("context menu", () => {
    const disposables: Code.Monaco.IDisposable[] = [];

    afterEach(() => {
      for (const d of disposables.splice(0)) d.dispose();
      vi.restoreAllMocks();
    });

    it(
      "should open a menu with the default actions on editor context menu",
      async () => {
        await renderEditor();
        await openMenu();
        await expect.element(item("Cut")).toBeInTheDocument();
        await expect.element(item("Copy")).toBeInTheDocument();
        await expect.element(item("Paste")).toBeInTheDocument();
        await expect.element(item("Format")).toBeInTheDocument();
      },
      MONACO_TIMEOUT,
    );

    it(
      "should append the consumer's extra items to the menu",
      async () => {
        await renderEditor({
          extraMenuItems: <Menu.Item itemKey="extra">Extra</Menu.Item>,
        });
        await openMenu();
        await expect.element(item("Extra")).toBeInTheDocument();
      },
      MONACO_TIMEOUT,
    );

    it.each([
      { label: "Cut", action: "editor.action.clipboardCutAction" },
      { label: "Copy", action: "editor.action.clipboardCopyAction" },
      { label: "Paste", action: "editor.action.clipboardPasteAction" },
      { label: "Format", action: "editor.action.formatDocument" },
    ])(
      "should focus the editor and trigger $label",
      async ({ label, action }) => {
        const editor = await renderEditor();
        editor.setSelection(SELECT_ALL);
        const focus = vi.spyOn(editor, "focus");
        const trigger = vi.spyOn(editor, "trigger");
        // A headless browser denies Paste the clipboard.
        vi.spyOn(navigator.clipboard, "readText").mockResolvedValue("");
        await openMenu();
        await item(label).click();
        expect(focus).toHaveBeenCalled();
        expect(trigger).toHaveBeenCalledWith("contextMenu", action, null);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should disable cut and copy when there is no selection",
      async () => {
        const editor = await renderEditor();
        const trigger = vi.spyOn(editor, "trigger");
        await openMenu();
        await item("Cut").click({ force: true });
        expect(trigger).not.toHaveBeenCalled();
      },
      MONACO_TIMEOUT,
    );

    it(
      "should hide the rename action when the cursor is not renameable",
      async () => {
        await renderEditor();
        await openMenu();
        await expect.element(item("Paste")).toBeInTheDocument();
        await expect.element(item("Rename")).not.toBeInTheDocument();
      },
      MONACO_TIMEOUT,
    );

    it(
      "should hide the rename action and report when a provider fails",
      async () => {
        const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
        const editor = await renderEditor();
        disposables.push(
          await registerRename(editor, () => Promise.reject(new Error("boom"))),
        );
        await vi.waitFor(() =>
          expect(errorSpy).toHaveBeenCalledWith(
            "failed to check rename availability",
            expect.anything(),
          ),
        );
        await openMenu();
        await expect.element(item("Paste")).toBeInTheDocument();
        await expect.element(item("Rename")).not.toBeInTheDocument();
        errorSpy.mockRestore();
      },
      MONACO_TIMEOUT,
    );

    it(
      "should show and trigger rename when the cursor is renameable",
      async () => {
        const editor = await renderEditor();
        disposables.push(
          await registerRename(editor, () => ({
            range: SELECT_ALL,
            text: "const",
          })),
        );
        const trigger = vi.spyOn(editor, "trigger");
        await openMenu();
        await expect.element(item("Rename")).toBeInTheDocument();
        await item("Rename").click();
        expect(trigger).toHaveBeenCalledWith(
          "contextMenu",
          "editor.action.rename",
          null,
        );
      },
      MONACO_TIMEOUT,
    );
  });

  describe("semantic tokens", () => {
    const TOKEN_CODE = "stand.pt\nreturn x";
    const LEGEND = { tokenTypes: ["channel", "keyword"], tokenModifiers: [] };
    // stand and pt on the first line, return and x on the second.
    const TOKENS = [0, 0, 5, 0, 0, 0, 6, 2, 0, 0, 1, 0, 6, 1, 0, 0, 7, 1, 0, 0];

    interface FakeProvider {
      /** Sets the tokens of the next reads, as numbers in the Monaco encoding. */
      setData: (data: number[]) => void;
      /** Holds each read until the returned function runs. */
      hold: () => () => void;
      /** Tells the editor that the tokens changed, as a server refresh does. */
      refresh: () => void;
      /** The result IDs of each read, in order. */
      provided: string[];
      /** The result IDs that the editor released, in order. */
      released: string[];
    }

    /** Registers a plaintext semantic tokens provider for the rest of the spec. */
    const registerTokens = async (data: number[]): Promise<FakeProvider> => {
      const monaco = await import("@codingame/monaco-vscode-editor-api");
      const changed = new monaco.Emitter<void>();
      let current = data;
      let gate: Promise<void> | null = null;
      const provided: string[] = [];
      const released: string[] = [];
      const registration = monaco.languages.registerDocumentSemanticTokensProvider(
        "plaintext",
        {
          onDidChange: changed.event,
          getLegend: () => LEGEND,
          provideDocumentSemanticTokens: async () => {
            const resultId = String(provided.length);
            provided.push(resultId);
            const result = { resultId, data: new Uint32Array(current) };
            if (gate != null) await gate;
            return result;
          },
          releaseDocumentSemanticTokens: (resultId) => {
            if (resultId != null) released.push(resultId);
          },
        },
      );
      onTestFinished(() => {
        registration.dispose();
        changed.dispose();
      });
      return {
        setData: (d) => {
          current = d;
        },
        hold: () => {
          let release = () => {};
          gate = new Promise((resolve) => {
            release = () => {
              gate = null;
              resolve();
            };
          });
          return release;
        },
        refresh: () => changed.fire(),
        provided,
        released,
      };
    };

    const tokensOf = (text: string, types: string[]): Code.SemanticToken[] => {
      const names = text.split(/[^a-z]+/).filter((n) => n.length > 0);
      let from = 0;
      return names.map((name, i) => {
        const offset = text.indexOf(name, from);
        from = offset + name.length;
        return { type: types[i], text: name, offset };
      });
    };

    it(
      "should report the tokens of a provider that registers after the editor opens",
      async () => {
        const onChange = vi.fn();
        await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await registerTokens(TOKENS);
        await expect
          .poll(() => onChange.mock.lastCall, { timeout: MONACO_TIMEOUT })
          .toEqual([
            tokensOf(TOKEN_CODE, ["channel", "channel", "keyword", "channel"]),
            TOKEN_CODE,
          ]);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should read the tokens again when the provider says they changed",
      async () => {
        const onChange = vi.fn();
        const provider = await registerTokens(TOKENS);
        await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await expect
          .poll(() => onChange.mock.lastCall?.[0], { timeout: MONACO_TIMEOUT })
          .toHaveLength(4);
        // The text stays the same, so only the refresh can bring the new tokens.
        provider.setData([0, 0, 5, 1, 0]);
        provider.refresh();
        await expect
          .poll(() => onChange.mock.lastCall)
          .toEqual([[{ type: "keyword", text: "stand", offset: 0 }], TOKEN_CODE]);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should report only tokens of the text that the editor holds",
      async () => {
        const onChange = vi.fn();
        const provider = await registerTokens(TOKENS);
        const editor = await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await expect
          .poll(() => onChange.mock.lastCall?.[0], { timeout: MONACO_TIMEOUT })
          .toHaveLength(4);
        const calls = onChange.mock.calls.length;
        const release = provider.hold();
        const read = provider.provided.length;
        // The editor reads at once on a refresh, and Monaco's highlighting reads only
        // in a later task, so the first new read is the editor's.
        provider.refresh();
        await expect.poll(() => provider.provided.length).toBeGreaterThan(read);
        const next = "return y";
        editor.setValue(next);
        provider.setData([0, 0, 6, 1, 0, 0, 7, 1, 0, 0]);
        release();
        // A refresh aborts the held read, so the held read must finish first.
        await expect.poll(() => provider.released).toContain(provider.provided[read]);
        provider.refresh();
        await expect
          .poll(() => onChange.mock.lastCall)
          .toEqual([tokensOf(next, ["keyword", "channel"]), next]);
        const texts = onChange.mock.calls.slice(calls).map(([, text]) => text);
        expect(texts).not.toContain(TOKEN_CODE);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should release the result of each read",
      async () => {
        const onChange = vi.fn();
        const provider = await registerTokens(TOKENS);
        await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await expect
          .poll(() => onChange.mock.calls.length, { timeout: MONACO_TIMEOUT })
          .toBeGreaterThan(0);
        provider.refresh();
        await expect.poll(() => onChange.mock.calls.length).toBeGreaterThan(1);
        // Monaco's own highlighting holds its latest result until it reads again.
        const held = () =>
          provider.provided.filter((id) => !provider.released.includes(id));
        expect(provider.provided.length).toBeGreaterThan(1);
        await expect.poll(() => held().length).toBeLessThanOrEqual(1);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should report a change of text only when the provider says the tokens changed",
      async () => {
        const onChange = vi.fn();
        const provider = await registerTokens(TOKENS);
        const editor = await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await expect
          .poll(() => onChange.mock.lastCall?.[0], { timeout: MONACO_TIMEOUT })
          .toHaveLength(4);
        const calls = onChange.mock.calls.length;
        const next = "return y";
        // The server lexes the new text but types it from its last analysis.
        provider.setData([0, 0, 6, 0, 0, 0, 7, 1, 1, 0]);
        editor.setValue(next);
        await sleep.sleep(TimeSpan.milliseconds(500));
        expect(onChange.mock.calls).toHaveLength(calls);
        provider.setData([0, 0, 6, 1, 0, 0, 7, 1, 0, 0]);
        provider.refresh();
        await expect
          .poll(() => onChange.mock.lastCall)
          .toEqual([tokensOf(next, ["keyword", "channel"]), next]);
        expect(onChange.mock.calls).toHaveLength(calls + 1);
      },
      MONACO_TIMEOUT,
    );

    it(
      "should skip a token whose type the legend does not hold",
      async () => {
        const onChange = vi.fn();
        await registerTokens([0, 0, 5, 7, 0, 0, 6, 2, 0, 0]);
        await renderEditor({
          initialValue: TOKEN_CODE,
          onSemanticTokensChange: onChange,
        });
        await expect
          .poll(() => onChange.mock.lastCall, { timeout: MONACO_TIMEOUT })
          .toEqual([[{ type: "channel", text: "pt", offset: 6 }], TOKEN_CODE]);
      },
      MONACO_TIMEOUT,
    );
  });
});
