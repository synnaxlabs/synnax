// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useId, useLayoutEffect, useState } from "react";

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

/** Props for {@link NameEditor}. */
export interface NameEditorProps extends Pick<Text.TextProps, "id" | "className"> {
  edit: NameEdit;
  /** The name when the edit starts. */
  children: string;
}

/**
 * Takes the place of a name while the user edits it, and starts with the name selected.
 */
export const NameEditor = ({
  edit,
  id: idProp,
  className,
  children,
}: NameEditorProps): ReactElement => {
  const baseId = useId();
  const id = idProp ?? baseId;
  // A change of the name from elsewhere never replaces the text under edit.
  const [name] = useState(children);
  useLayoutEffect(() => {
    void Text.asyncEdit(id).then(([, renamed]) => {
      if (!renamed) edit.end();
    });
  }, [edit]);
  const handleChange = (next: string): Promise<boolean> => {
    const saved = edit.save(next);
    edit.end(saved);
    // The caller of the edit reports the error.
    return saved.catch(() => false);
  };
  return (
    <Text.Editable
      id={id}
      className={className}
      value={name}
      onChange={handleChange}
      allowDoubleClick={false}
      isolated
      overflow="fade"
    />
  );
};
