#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from keyring.errors import KeyringError

from synnax import config
from synnax.cli.prompt import Prompt
from synnax.exceptions import ConfigurationError


def log_out() -> bool:
    """Deletes the saved Core and its API key from this computer. Prints why a logout
    fails.

    :returns: Whether the logout succeeded. Having no saved Core is a success.
    """
    prompt = Prompt()
    try:
        address = config.default_clusters().delete()
    except ConfigurationError as e:
        prompt.error(str(e))
        return False
    except (OSError, KeyringError) as e:
        prompt.error(f"Cannot delete the saved login: {e}")
        return False
    if address is None:
        prompt.info("No Core is saved. Nothing to log out of.")
        return True
    prompt.info(
        f"Logged out of {address}. The API key stays valid on the Core until you "
        "delete it in the Console."
    )
    return True
