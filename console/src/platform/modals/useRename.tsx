// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Flux } from "@synnaxlabs/pluto";
import { errors, strings } from "@synnaxlabs/x";
import { useState } from "react";

import { createPrompt } from "@/platform/modals/factory";
import { useBusy } from "@/platform/modals/Modal";
import type { Session } from "@/session";

/** An action offered in place of a name, such as an import from a file. */
export interface RenameAlternative {
  label: string;
  icon?: Icon.ReactElement;
  /** Runs after the prompt closes with no name. */
  onClick: () => void;
}

export interface RenameParams {
  /** Labels the button that commits the name. Defaults to "Save". */
  action?: string;
  allowEmpty?: boolean;
  initialValue?: string;
  label?: string;
  /** Says what the value does, in one line under the field. */
  description?: string;
  title?: string;
  icon?: Icon.ReactElement;
  alternative?: RenameAlternative;
  /** Returns why the prompt cannot save a name, or undefined when it can. The prompt
   * shows the reason and stays open. */
  validate?: (name: string) => string | undefined;
  /** Saves the name while the prompt is open, and resolves to whether it saved. The
   * prompt closes only on a saved name, and shows the message of an error. Pass opts to
   * an update, and the prompt shows a name that the Core refuses. */
  save?: (name: string, opts: Flux.UpdateOptions) => Promise<boolean>;
}

const Rename = ({
  action = "Save",
  allowEmpty = false,
  label = "Name",
  title = "Name",
  initialValue = "",
  icon,
  alternative,
  description,
  validate,
  save,
  close,
}: Session.Modals.ContentProps<RenameParams, string>) => {
  const [name, setName] = useState(initialValue);
  const nameRef = useSyncedRef(name);
  const [error, setError] = useState<string | undefined>(undefined);
  const trimmed = strings.trimSpace(name);
  const blank = trimmed === "";
  const [saving, setSaving] = useState(false);
  useBusy(saving);
  const handleSave = async (save: NonNullable<RenameParams["save"]>) => {
    const opts: Flux.UpdateOptions = {
      showError: (error) => {
        const refusal = Flux.refusalOf(error);
        if (refusal?.field !== "name" || nameRef.current !== name) return false;
        setError(refusal.message);
        return true;
      },
    };
    setSaving(true);
    let saved = false;
    try {
      saved = await save(trimmed, opts);
    } catch (e) {
      setError(errors.fromUnknown(e).message);
    }
    setSaving(false);
    if (saved) close(trimmed);
  };
  const handleClick = () => {
    if (!blank) {
      const reason = validate?.(trimmed);
      if (reason != null) return setError(reason);
      if (save == null) return close(trimmed);
      return void handleSave(save);
    }
    if (allowEmpty) return close();
    setError(`${label} is required`);
  };
  return (
    <Modal.Frame>
      <Modal.Header icon={icon}>{title}</Modal.Header>
      <Modal.Body>
        <Input.Item
          label={label}
          required={!allowEmpty}
          helpText={error ?? description}
          status={error != null ? "error" : "success"}
          padHelpText
        >
          <Input.Text
            autoFocus
            placeholder={label}
            level="h2"
            variant="text"
            value={name}
            onChange={(next) => {
              setName(next);
              setError(undefined);
            }}
            selectOnFocus
          />
        </Input.Item>
      </Modal.Body>
      <Modal.Footer>
        {alternative != null && (
          <Nav.Bar.Start>
            <Button.Button
              variant="text"
              disabled={saving}
              onClick={() => {
                close();
                alternative.onClick();
              }}
            >
              {alternative.icon}
              {alternative.label}
            </Button.Button>
          </Nav.Bar.Start>
        )}
        <Nav.Bar.End x align="center">
          <Button.Button
            status={saving ? "loading" : "success"}
            disabled={!allowEmpty && blank}
            variant="filled"
            onClick={handleClick}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            {action}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useRename = createPrompt<string, RenameParams>(Rename);

const RENAME_ICON = <Icon.Rename />;

/** Saves a new name, and resolves to whether it did. An edit in place gives no opts. */
export interface SaveName {
  (name: string, opts?: Flux.UpdateOptions): Promise<boolean>;
}

/**
 * Renames a resource where its name shows, or in a dialog where no name can be edited.
 * The dialog shows a name that the Core refuses, and stays open.
 * @param typeName - What the title of the dialog calls the resource, such as "Range".
 * @param editName - The edit that the menu got from the surface it opened over.
 * @returns a function that takes the current name and saves the new one.
 */
export const useEditName = (
  typeName: string,
  editName?: Menu.EditName,
): ((name: string, save: SaveName) => Promise<void>) => {
  const prompt = useRename();
  return async (name, save) => {
    if (editName != null) return await editName(save);
    await prompt({
      initialValue: name,
      title: `${typeName}.Rename`,
      icon: RENAME_ICON,
      save: async (next, opts) => next === name || (await save(next, opts)),
    });
  };
};
