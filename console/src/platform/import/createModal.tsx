// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/import/createModal.css";

import { TooLargeError } from "@synnaxlabs/client";
import type { UploadBody } from "@synnaxlabs/freighter";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { FS } from "@/platform/fs";
import { Impact } from "@/platform/impact";
import { isZipFile, zipFiles } from "@/platform/import/zip";
import { Modals } from "@/platform/modals";
import { Runtime } from "@/platform/runtime";

export interface CreateModalArgs {
  /** The modal's header text, e.g. "Project.Import". */
  header: string;
  /** Names the imported kind in picker titles and statuses, e.g. "project". */
  resourceName: string;
  /**
   * A hook returning the import call: it uploads the zipped bundle named by the source
   * archive or folder's name and returns the imported resource's name for the success
   * status.
   */
  useOnImport: () => (bundle: UploadBody, filename: string) => Promise<string>;
}

/**
 * Creates a modal hook that imports a bundle from a .zip export or its extracted
 * folder: drop either onto the zone, click it to browse for a .zip, or use the folder
 * button for a directory picker. The Core owns the bundle format, so a folder's files
 * are zipped with their relative paths and uploaded untouched.
 */
export const createModal = ({ header, resourceName, useOnImport }: CreateModalArgs) => {
  const Import = ({
    close,
  }: Modals.ContentProps<Record<never, never>, void>): ReactElement => {
    const onImport = useOnImport();
    const handleError = Status.useErrorHandler();
    const addStatus = Status.useAdder();
    const errorMessage = `Failed to import ${resourceName}`;

    const importZip = async (bundle: UploadBody, filename: string): Promise<void> => {
      let name: string;
      try {
        name = await onImport(bundle, filename);
      } catch (e) {
        if (!TooLargeError.matches(e)) return handleError(e, errorMessage);
        addStatus({
          variant: "error",
          message: errorMessage,
          description: Impact.IMPORT_TOO_LARGE,
        });
        return;
      }
      addStatus({ variant: "success", name, message: `Imported ${resourceName}` });
      close();
    };

    const handlePickZip = (): void =>
      handleError(async () => {
        const file = await Runtime.pickFiles({
          title: `Import ${resourceName}`,
          extension: "zip",
        });
        if (file == null) return;
        await importZip(await file.read(), file.path);
      }, errorMessage);

    const handlePickDirectory = (): void =>
      handleError(async () => {
        const directory = await Runtime.pickDirectory({
          title: `Import ${resourceName}`,
        });
        if (directory == null) return;
        await importZip(zipFiles(directory.files), directory.name);
      }, errorMessage);

    const handleDrop = (entries: FileSystemEntry[]): void =>
      handleError(async () => {
        if (entries.length !== 1) throw new Error("Drop a single .zip file or folder.");
        const [entry] = entries;
        if (FS.isDirectoryEntry(entry)) {
          await importZip(zipFiles(await FS.readDirectoryFiles(entry)), entry.name);
          return;
        }
        if (!FS.isFileEntry(entry))
          throw new Error("The dropped item is not a file or folder.");
        const file = await FS.readEntryFile(entry);
        if (!isZipFile(file.name))
          throw new Error(`"${file.name}" is not a .zip file.`);
        await importZip(file, file.name);
      }, errorMessage);

    return (
      <Modal.Frame className={CSS.B("import-modal")}>
        <Modal.Header icon={<Icon.Import />}>{header}</Modal.Header>
        <Modal.Body>
          <FS.DropZone
            className={CSS.BE("import-modal", "zone")}
            y
            gap="small"
            onDrop={handleDrop}
            onClick={handlePickZip}
          >
            <Text.Text level="h1" color={9}>
              <Icon.Import />
            </Text.Text>
            <Text.Text level="p" color={9}>
              Drop a .zip or folder here
            </Text.Text>
            <Text.Text level="small" color={8}>
              or click to browse
            </Text.Text>
            <Button.Button variant="text" size="small" onClick={handlePickDirectory}>
              Select folder
            </Button.Button>
          </FS.DropZone>
        </Modal.Body>
      </Modal.Frame>
    );
  };
  return Modals.create(Import);
};
