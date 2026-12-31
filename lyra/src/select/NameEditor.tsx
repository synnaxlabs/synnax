// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/select/NameEditor.css";

import { sleep, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useId, useLayoutEffect, useState } from "react";

import { context } from "@/context";
import { CSS } from "@/css";
import type { Menu } from "@/menu";
import { Text } from "@/text";

/** The edit of the name of one item. */
export interface NameEdit {
  /** The key of the item, as the menu gives it. */
  key: string;
  save: Menu.SaveName;
  /** Ends the edit, once the save settles if there is one. */
  end: (saved?: Promise<unknown>) => void;
}

/** Return value of {@link useNameEdit}. */
export interface UseNameEditReturn {
  /** The edit under way. */
  edit: NameEdit | null;
  /** Returns what starts an edit of the item with the key. */
  editNameOf: (key: string) => Menu.EditName;
}

/** Holds the edit of a name, so that only the item under edit mounts an editor. */
export const useNameEdit = (): UseNameEditReturn => {
  const [edit, setEdit] = useState<NameEdit | null>(null);
  const editNameOf =
    (key: string): Menu.EditName =>
    (save) => {
      const ended = new Promise<unknown>((end) => setEdit({ key, save, end }));
      const clear = (): void => setEdit((prev) => (prev?.save === save ? null : prev));
      ended.then(clear, clear);
      return ended as Promise<void>;
    };
  return { edit, editNameOf };
};

/** Holds the edit of the name of an option in an open `Select.Dialog`. */
export const [OptionNameEditContext, useOptionNameEdit] =
  context.create<NameEdit | null>({
    defaultValue: null,
    displayName: "Select.OptionNameEditContext",
  });

// The longest a saved edit waits for the new name.
const LANDING_LIMIT = TimeSpan.seconds(1);

interface Landing {
  landed: Promise<void>;
  land: () => void;
}

const createLanding = (): Landing => {
  let land = (): void => {};
  const landed = new Promise<void>((resolve) => (land = resolve));
  return { landed, land };
};

/** Props for {@link NameEditor}. */
export interface NameEditorProps {
  edit: NameEdit;
  /** The name when the edit starts. */
  children: string;
}

/**
 * Takes the place of a name while the user edits it, and starts with the name selected.
 */
export const NameEditor = ({ edit, children }: NameEditorProps): ReactElement => {
  const id = useId();
  // A change of the name from elsewhere never replaces the text under edit.
  const [name] = useState(children);
  useLayoutEffect(() => {
    void Text.asyncEdit(id).then(([, renamed]) => {
      if (!renamed) edit.end();
    });
  }, [edit]);
  // A press outside can close a list around the name before the focus moves, and the
  // edit saves only when the name loses the focus.
  useEffect(() => {
    const handlePress = ({ target }: PointerEvent): void => {
      const { activeElement: active } = document;
      if (!(active instanceof HTMLElement) || active.id !== id) return;
      if (!(target instanceof Node && active.contains(target))) active.blur();
    };
    document.addEventListener("pointerdown", handlePress, true);
    return () => document.removeEventListener("pointerdown", handlePress, true);
  }, [id]);
  // A save can end before the new name arrives, and the old one would flash between.
  const [{ landed, land }] = useState(createLanding);
  useEffect(() => {
    if (children !== name) land();
  }, [children, name, land]);
  const handleChange = (next: string): Promise<boolean> => {
    const saved = edit.save(next);
    edit.end(
      saved.then(async (ok) => {
        if (ok) await Promise.race([landed, sleep.sleep(LANDING_LIMIT)]);
      }),
    );
    // The caller of the edit reports the error.
    return saved.catch(() => false);
  };
  return (
    <Text.Editable
      el="span"
      id={id}
      className={CSS.BE("select", "name-editor")}
      value={name}
      onChange={handleChange}
      allowDoubleClick={false}
      isolated
      overflow="fade"
    />
  );
};
