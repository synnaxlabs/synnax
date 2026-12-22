// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/user/Picture.css";

import type { user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { User } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { pickPicture } from "@/feature/user/pickPicture";
import { CSS } from "@/platform/css";
import { Settings } from "@/platform/settings";

interface ItemsProps {
  onUpload: () => void;
  onRemove: () => void;
}

const Items = ({ onUpload, onRemove }: ItemsProps): ReactElement => {
  const { close } = Dialog.useContext();
  const handleUpload = (): void => {
    close();
    onUpload();
  };
  const handleRemove = (): void => {
    close();
    onRemove();
  };
  return (
    <Menu.Menu>
      <Menu.Item itemKey="upload" onClick={handleUpload}>
        <Icon.Import />
        Upload new picture
      </Menu.Item>
      <Menu.Item itemKey="remove" onClick={handleRemove}>
        <Icon.Delete />
        Remove picture
      </Menu.Item>
    </Menu.Menu>
  );
};

export interface PictureProps {
  current: user.User;
}

/** The setting for the logged-in user's own picture, which every user may change. */
export const Picture = ({ current }: PictureProps): ReactElement => {
  const { data: image } = User.useAvatarImage({ key: current.key });
  const { update: setAvatar } = User.useSetAvatar();
  const { update: removeAvatar } = User.useRemoveAvatar();
  const [unreadable, setUnreadable] = useState(false);
  const upload = async (): Promise<void> => {
    let picked: Uint8Array<ArrayBuffer> | null;
    try {
      picked = await pickPicture();
    } catch (e) {
      console.error(e);
      setUnreadable(true);
      return;
    }
    if (picked == null) return;
    setUnreadable(false);
    setAvatar({ key: current.key, image: picked });
  };
  const handleUpload = (): void => void upload();
  const handleRemove = (): void => {
    setUnreadable(false);
    removeAvatar(current.key);
  };
  return (
    <Settings.Entry
      label="Picture"
      description={
        unreadable ? (
          <Text.Text level="small" status="error">
            Cannot read that file. Pick a JPEG, PNG, WebP, or GIF picture.
          </Text.Text>
        ) : (
          "Other users see this picture beside your name."
        )
      }
    >
      <div className={CSS.B("user-picture")}>
        <User.Avatar user={current} size="huge" />
        <div className={CSS.BE("user-picture", "edit")}>
          {image == null ? (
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
              <Menu.Dialog>
                <Items onUpload={handleUpload} onRemove={handleRemove} />
              </Menu.Dialog>
            </Dialog.Frame>
          )}
        </div>
      </div>
    </Settings.Entry>
  );
};
