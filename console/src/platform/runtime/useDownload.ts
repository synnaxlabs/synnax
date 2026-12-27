// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { errors, filename } from "@synnaxlabs/x";
import { save } from "@tauri-apps/plugin-dialog";
import { writeFile } from "@tauri-apps/plugin-fs";

import { Session } from "@/session";

interface WindowWithShowSaveFilePicker extends Window {
  showSaveFilePicker: (options: {
    suggestedName?: string;
  }) => Promise<FileSystemFileHandle>;
}

export interface DownloadParams {
  /**
   * Opens the stream to download. It is called once the user has picked a place, because
   * the Core cuts off a reader that waits.
   */
  stream: () => ReadableStream<Uint8Array> | Promise<ReadableStream<Uint8Array>>;
  /**
   * The resource name. It titles the save dialog and names the statuses; its sanitized
   * form names the file.
   */
  name: string;
  /** The extension of the file to download, without a leading dot. */
  extension: string;
  /** A callback to invoke when the download starts. */
  onDownloadStart?: () => void;
}

type Method = "picker" | "tauri" | "memory";

const getMethod = (): Method => {
  // The browser's file stream download is the fastest.
  if (
    "showSaveFilePicker" in window &&
    typeof (window as WindowWithShowSaveFilePicker).showSaveFilePicker === "function"
  )
    return "picker";
  // Tauri's stream writer does not load the file into memory.
  if (Session.Runtime.ENGINE === "tauri") return "tauri";
  return "memory";
};

/**
 * @returns true if a download streams to the file system, and false if it loads the
 * file into memory first.
 */
export const canStreamDownload = (): boolean => getMethod() !== "memory";

/**
 * Returns a callback that downloads a stream to the file system, using the most
 * performant method the runtime offers and reporting progress through statuses.
 */
export const useDownload = (): ((params: DownloadParams) => Promise<void>) => {
  const addStatus = Status.useAdder();
  return async ({
    stream,
    name,
    extension,
    onDownloadStart,
  }: DownloadParams): Promise<void> => {
    const nameWithExtension = filename.sanitize(name, `.${extension}`);
    const addStartStatus = (location: string) => {
      onDownloadStart?.();
      addStatus({
        variant: "info",
        name,
        message: "Downloading file",
        description: `Saving to ${location}.`,
      });
    };
    const addFinishStatus = (location: string) =>
      addStatus({
        variant: "success",
        name,
        message: "Downloaded file",
        description: `Saved to ${location}.`,
      });
    const method = getMethod();
    if (method === "picker") {
      let fileHandle: FileSystemFileHandle;
      try {
        fileHandle = await (window as WindowWithShowSaveFilePicker).showSaveFilePicker({
          suggestedName: nameWithExtension,
        });
      } catch (error) {
        if (error instanceof DOMException && error.name === "AbortError") return;
        throw errors.fromUnknown(error);
      }
      const source = await stream();
      try {
        const writable = await fileHandle.createWritable();
        addStartStatus(Status.inlineCode(fileHandle.name));
        await source.pipeTo(writable);
      } catch (error) {
        // A rejection before pipeTo starts leaves the response stream open, so cancel
        // it. After a pipeTo failure, pipeTo has canceled the source and this cancel
        // rejects.
        await source.cancel().catch(console.error);
        throw errors.fromUnknown(error);
      }
      addFinishStatus(Status.inlineCode(fileHandle.name));
      return;
    }
    if (method === "tauri") {
      const savePath = await save({
        title: `Download ${name}`,
        defaultPath: nameWithExtension,
        filters: [{ name: extension.toUpperCase(), extensions: [extension] }],
      });
      if (savePath == null) return;
      const source = await stream();
      addStartStatus(Status.inlineCode(savePath));
      await writeFile(savePath, source);
      addFinishStatus(Status.inlineCode(savePath));
      return;
    }
    // The fallback loads the file into memory.
    const source = await stream();
    addStartStatus("Downloads");
    const blob = await new Response(source).blob();
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = nameWithExtension;
    link.click();
    URL.revokeObjectURL(link.href);
    link.remove();
    addFinishStatus("Downloads");
  };
};
