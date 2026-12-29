// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/user/Picture.css";

import { user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Credential, User } from "@synnaxlabs/pluto";
import { type ReactElement, type ReactNode, useState } from "react";

import { cropPicture, pickPicture } from "@/feature/user/pickPicture";
import { useCropModal } from "@/feature/user/useCropModal";
import { CSS } from "@/platform/css";
import { Settings } from "@/platform/settings";

interface ItemsProps {
  onUpload: () => void;
  /** Leave out to hide the item. */
  onReset?: () => void;
  /** Leave out to hide the item. */
  onRemove?: () => void;
}

const Items = ({ onUpload, onReset, onRemove }: ItemsProps): ReactElement => {
  const { close } = Dialog.useContext();
  const handleUpload = (): void => {
    close();
    onUpload();
  };
  const handleReset = (): void => {
    close();
    onReset?.();
  };
  const handleRemove = (): void => {
    close();
    onRemove?.();
  };
  return (
    <Menu.Menu>
      <Menu.Item itemKey="upload" onClick={handleUpload}>
        <Icon.Import />
        {onRemove == null ? "Upload picture" : "Upload new picture"}
      </Menu.Item>
      {onReset != null && (
        <Menu.Item itemKey="reset" onClick={handleReset}>
          <Icon.Reset />
          Use picture from provider
        </Menu.Item>
      )}
      {onRemove != null && (
        <Menu.Item itemKey="remove" onClick={handleRemove}>
          <Icon.Delete />
          Remove picture
        </Menu.Item>
      )}
    </Menu.Menu>
  );
};

export interface PictureProps {
  current: user.User;
}

/** The setting for the logged-in user's own picture, which every user may change. */
export const Picture = ({ current }: PictureProps): ReactElement => {
  const { data: source } = User.useAvatarSource({ key: current.key });
  const { data: links = [] } = Credential.OIDC.useResult({
    subject: user.resourceID(current.key),
  });
  const { update: setAvatar } = User.useSetAvatar();
  const { update: removeAvatar } = User.useRemoveAvatar();
  const [note, setNote] = useState<"unreadable" | "reset" | null>(null);
  const { update: resetAvatar } = User.useResetAvatar({
    afterSuccess: () => setNote("reset"),
  });
  const shown = source === "uploaded" || source === "provider";
  // The Core copies a provider's picture only for a user who made no choice.
  const resettable =
    links.length > 0 && (source === "uploaded" || source === "removed");
  const frame = useCropModal();
  const handleError = Status.useErrorHandler();
  const upload = async (): Promise<void> => {
    let picture: OffscreenCanvas | null;
    try {
      picture = await pickPicture();
    } catch (e) {
      console.error(e);
      setNote("unreadable");
      return;
    }
    if (picture == null) return;
    setNote(null);
    const framed = await frame({ picture });
    if (framed == null) return;
    setAvatar({ key: current.key, image: await cropPicture(framed) });
  };
  const handleUpload = (): void => handleError(upload, "Failed to upload picture");
  const handleRemove = (): void => {
    setNote(null);
    removeAvatar(current.key);
  };
  const handleReset = (): void => resetAvatar(current.key);
  let description: ReactNode = "Other users see this picture beside your name.";
  if (note === "unreadable")
    description = (
      <Text.Text level="small" status="error">
        Cannot read that file. Pick a JPEG, PNG, WebP, or GIF picture.
      </Text.Text>
    );
  else if (note === "reset")
    description =
      "If your provider has a picture of you, it appears at your next login through it.";
  return (
    <Settings.Entry label="Picture" description={description}>
      <div className={CSS.B("user-picture")}>
        <User.Avatar user={current} size="huge" />
        <div className={CSS.BE("user-picture", "edit")}>
          {!shown && !resettable ? (
            <Button.Button
              variant="outlined"
              size="tiny"
              tooltip="Upload picture"
              aria-label="Upload picture"
              onClick={handleUpload}
            >
              <Icon.Edit />
            </Button.Button>
          ) : (
            <Dialog.Frame>
              <Dialog.Trigger
                hideCaret
                variant="outlined"
                size="tiny"
                full={false}
                tooltip="Change picture"
                aria-label="Change picture"
              >
                <Icon.Edit />
              </Dialog.Trigger>
              <Menu.Dialog aria-label="Picture">
                <Items
                  onUpload={handleUpload}
                  onReset={resettable ? handleReset : undefined}
                  onRemove={shown ? handleRemove : undefined}
                />
              </Menu.Dialog>
            </Dialog.Frame>
          )}
        </div>
      </div>
    </Settings.Entry>
  );
};
