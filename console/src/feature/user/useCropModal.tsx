// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Crop } from "@synnaxlabs/lyra/crop";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { type ReactElement, useState } from "react";

import { type Framed, rotatePicture, SIDE } from "@/feature/user/pickPicture";
import { Modals } from "@/platform/modals";
import type { Session } from "@/session";

export interface CropModalParams {
  picture: OffscreenCanvas;
}

const CropModal = ({
  picture,
  close,
}: Session.Modals.ContentProps<CropModalParams, Framed>): ReactElement => {
  const [framed, setFramed] = useState<Framed>(() => ({
    picture,
    square: Crop.center(picture),
  }));
  const handleRotate = (): void =>
    setFramed({
      picture: rotatePicture(framed.picture),
      square: Crop.rotate(framed.picture, framed.square),
    });
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Crop />}>Crop picture</Modal.Header>
      <Modal.Body>
        <Crop.Crop
          image={framed.picture}
          value={framed.square}
          onChange={(square) => setFramed((prev) => ({ ...prev, square }))}
          outputSide={SIDE}
          label="Picture"
        >
          <Button.Button
            variant="text"
            tooltip="Rotate"
            aria-label="Rotate"
            onClick={handleRotate}
          >
            <Icon.RotateGroup.CW />
          </Button.Button>
        </Crop.Crop>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            shortcut={Shortcut.CANCEL_COMMAND}
            onClick={() => close()}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            onClick={() => close(framed)}
          >
            Save
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/**
 * Lets the user move, zoom, and rotate a picture under a square frame. Resolves with
 * the picture and the framed square, or null when the user cancels.
 */
export const useCropModal = Modals.createPrompt<Framed, CropModalParams>(CropModal);
