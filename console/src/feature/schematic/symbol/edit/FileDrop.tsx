// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { FS } from "@/platform/fs";
import { Runtime } from "@/platform/runtime";

const isSVGFile = (name: string): boolean => name.toLowerCase().endsWith(".svg");

export interface FileDropProps extends Omit<Flex.BoxProps, "onDrop" | "onClick"> {
  onContentsChange: (contents: string, filename?: string) => void;
  enabled?: boolean;
}

export const FileDrop = ({
  onContentsChange,
  children,
  enabled = true,
  ...rest
}: FileDropProps): ReactElement => {
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  const loadSVG = (name: string, read: () => Promise<string>): void => {
    if (!isSVGFile(name)) {
      addStatus({
        variant: "error",
        name,
        message: "Failed to read file",
        description: "The file is not an SVG.",
      });
      return;
    }
    handleError(
      async () => {
        const contents = await read();
        const nameWithoutExt = name.replace(/\.svg$/i, "");
        const properName =
          nameWithoutExt === "" ? undefined : strings.toProperNoun(nameWithoutExt);
        onContentsChange(contents, properName);
      },
      { message: "Failed to read file", name },
    );
  };

  const handleDrop = (entries: FileSystemEntry[]): void => {
    const [entry] = entries;
    if (entry == null || !FS.isFileEntry(entry)) return;
    handleError(async () => {
      const file = await FS.readEntryFile(entry);
      loadSVG(file.name, () => file.text());
    }, "Failed to load dropped SVG file");
  };

  const handleFileSelect = () =>
    handleError(async () => {
      const file = await Runtime.pickFiles({
        title: "Select an SVG file",
        extension: "svg",
      });
      if (file == null) return;
      loadSVG(file.path, async () =>
        new TextDecoder().decode(await Runtime.toBytes(await file.read())),
      );
    }, "Failed to load SVG file");

  return (
    <FS.DropZone
      grow
      className={CSS.cls(
        CSS.B("file-drop"),
        CSS.B("schematic-file-drop"),
        enabled && CSS.M("enabled"),
      )}
      onDrop={handleDrop}
      {...rest}
    >
      {enabled && (
        <Flex.Box
          y
          align="center"
          center
          className={CSS.B("schematic-file-drop-overlay")}
        >
          <Flex.Box
            y
            align="center"
            gap="large"
            className={CSS.BE("file-drop", "card")}
          >
            <Icon.Tile size="huge">
              <Icon.Import />
            </Icon.Tile>
            <Flex.Box y align="center" gap="small">
              <Text.Text level="h4" weight={500}>
                Add a drawing
              </Text.Text>
              <Text.Text level="small" color={9}>
                Drop an SVG file here, or choose one from your computer.
              </Text.Text>
            </Flex.Box>
            <Button.Button variant="outlined" size="small" onClick={handleFileSelect}>
              Select file
            </Button.Button>
          </Flex.Box>
        </Flex.Box>
      )}
      {children}
    </FS.DropZone>
  );
};
