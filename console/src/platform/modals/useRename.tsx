// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/modals/useRename.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { errors, strings } from "@synnaxlabs/x";
import { useState } from "react";

import { CSS } from "@/platform/css";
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
  /** Says what the value does, under the field. */
  description?: string;
  title?: string;
  icon?: Icon.ReactElement;
  alternative?: RenameAlternative;
  /** Returns why the prompt cannot save a name, or undefined when it can. The prompt
   * shows the reason and stays open. */
  validate?: (name: string) => string | undefined;
  /** Saves the name before the prompt closes. The prompt shows the message of an error
   * and stays open. It also stays open when save resolves false, as after a cancel. */
  save?: (name: string) => Promise<boolean>;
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
  const [error, setError] = useState<string | undefined>(undefined);
  const trimmed = strings.trimSpace(name);
  const blank = trimmed === "";
  const [saving, setSaving] = useState(false);
  useBusy(saving);
  const handleSave = async (save: (value: string) => Promise<boolean>) => {
    setSaving(true);
    let reason: string | undefined;
    let saved = false;
    try {
      saved = await save(trimmed);
    } catch (e) {
      reason = errors.fromUnknown(e).message;
    }
    setSaving(false);
    if (saved) close(trimmed);
    else setError(reason);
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
    <Modal.Frame className={CSS.B("rename")}>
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
            status="success"
            disabled={saving || (!allowEmpty && blank)}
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

/**
 * Asks for the new name of a resource, for a surface that does not edit it in place.
 * @param typeName - What the title calls the resource, such as "Range".
 * @returns a function that takes the current name. It resolves to null when the user
 * cancels or keeps the name.
 */
export const useAskName = (
  typeName: string,
): ((name: string) => Promise<string | null>) => {
  const prompt = useRename();
  return async (name) => {
    const next = await prompt({
      initialValue: name,
      title: `${typeName}.Rename`,
      icon: RENAME_ICON,
    });
    return next === name ? null : next;
  };
};

/**
 * Renames a resource where its name shows, or in a dialog where no name can be edited.
 * @param typeName - What the title of the dialog calls the resource, such as "Range".
 * @param editName - The edit that the menu got from the surface it opened over.
 * @returns a function that takes the current name and saves the new one.
 */
export const useEditName = (
  typeName: string,
  editName?: Menu.EditName,
): ((name: string, save: Menu.SaveName) => Promise<void>) => {
  const askName = useAskName(typeName);
  return async (name, save) => {
    if (editName != null) return await editName(save);
    const next = await askName(name);
    if (next != null) await save(next);
  };
};
