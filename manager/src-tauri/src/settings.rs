// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::fmt::{Display, Formatter};
use std::net::IpAddr;
use std::str::FromStr;

use serde::{Deserialize, Serialize};

/// The new values that a person saves together. Each setting that is absent stays as it
/// is.
#[derive(Clone, Copy, Debug, Default, Deserialize, PartialEq, Eq, Serialize)]
#[serde(default)]
pub struct Settings {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub port: Option<u16>,
    /// Whether other computers must use TLS.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub encryption: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub networks: Option<Networks>,
    /// The free space at which the Core stops saving, in megabytes.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub disk_reserve: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub driver: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub verbose: Option<bool>,
    /// Whether the Console can update the Core.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub console_updates: Option<bool>,
}

/// Writes the settings as `synnax service set` takes them. The words end up in a
/// command of an administrator, so each type here lets nothing else through.
impl Display for Settings {
    fn fmt(&self, f: &mut Formatter<'_>) -> std::fmt::Result {
        let on_or_off = |on: bool| if on { "on" } else { "off" }.to_owned();
        let words = [
            ("port", self.port.map(|port| port.to_string())),
            ("encryption", self.encryption.map(on_or_off)),
            ("networks", self.networks.map(String::from)),
            (
                "disk-reserve",
                self.disk_reserve.map(|size| size.to_string()),
            ),
            ("driver", self.driver.map(on_or_off)),
            ("verbose", self.verbose.map(on_or_off)),
            ("console-updates", self.console_updates.map(on_or_off)),
        ];
        let mut separator = "";
        for (name, value) in words {
            if let Some(value) = value {
                write!(f, "{separator}{name} {value}")?;
                separator = " ";
            }
        }
        Ok(())
    }
}

/// The networks from which the Core takes connections, besides this computer itself.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq, Serialize)]
#[serde(try_from = "String", into = "String")]
pub enum Networks {
    None,
    All,
    One(Network),
}

impl TryFrom<String> for Networks {
    type Error = String;

    fn try_from(text: String) -> Result<Self, String> {
        Ok(match text.as_str() {
            "none" => Self::None,
            "all" => Self::All,
            network => Self::One(network.parse()?),
        })
    }
}

impl From<Networks> for String {
    fn from(networks: Networks) -> Self {
        match networks {
            Networks::None => "none".into(),
            Networks::All => "all".into(),
            Networks::One(network) => network.to_string(),
        }
    }
}

/// The addresses that start with the same bits.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Network {
    /// The first address.
    first: IpAddr,
    /// How many bits the addresses share.
    bits: u8,
}

impl Network {
    /// Returns the network of the address whose addresses share the given number of
    /// bits.
    pub fn new(address: IpAddr, bits: u8) -> Self {
        let rest = |size: u8| u32::from(size.saturating_sub(bits));
        let first = match address {
            IpAddr::V4(address) => {
                let mask = u32::MAX.checked_shl(rest(32)).unwrap_or(0);
                IpAddr::V4((address.to_bits() & mask).into())
            }
            IpAddr::V6(address) => {
                let mask = u128::MAX.checked_shl(rest(128)).unwrap_or(0);
                IpAddr::V6((address.to_bits() & mask).into())
            }
        };
        Self { first, bits }
    }
}

impl FromStr for Network {
    type Err = String;

    fn from_str(text: &str) -> Result<Self, String> {
        let error = || format!("{text:?} is no network");
        let (address, bits) = text.split_once('/').ok_or_else(error)?;
        let address: IpAddr = address.parse().map_err(|_| error())?;
        let bits = bits.parse().map_err(|_| error())?;
        let size = if address.is_ipv4() { 32 } else { 128 };
        if bits > size {
            return Err(error());
        }
        Ok(Self::new(address, bits))
    }
}

impl Display for Network {
    fn fmt(&self, f: &mut Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}/{}", self.first, self.bits)
    }
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;

    #[test]
    fn writes_only_the_settings_that_change() {
        for (settings, want) in [
            (json!({}), ""),
            (json!({ "port": 9091 }), "port 9091"),
            (
                json!({ "networks": "192.168.1.20/24", "driver": false }),
                "networks 192.168.1.0/24 driver off",
            ),
        ] {
            let settings: Settings = serde_json::from_value(settings).unwrap();
            assert_eq!(settings.to_string(), want);
        }
    }

    #[test]
    fn gives_the_pages_what_they_sent() {
        let settings = json!({ "networks": "none", "disk_reserve": 2000, "verbose": true });
        let read: Settings = serde_json::from_value(settings.clone()).unwrap();
        assert_eq!(serde_json::to_value(read).unwrap(), settings);
    }

    #[test]
    fn refuses_a_value_that_is_no_setting() {
        // The words end up in a command, so nothing else may.
        for hostile in [
            json!({ "port": 70000 }),
            json!({ "port": "9091 driver off" }),
            json!({ "networks": "" }),
            json!({ "networks": "all driver off" }),
            json!({ "networks": "192.168.1.0" }),
            json!({ "networks": "192.168.1.0/24 --help" }),
            json!({ "networks": "192.168.1.0/33" }),
            json!({ "networks": "192.168.1.0/-1" }),
            json!({ "networks": "fe80::1%en0/64" }),
            json!({ "networks": "fd00::/129" }),
            json!({ "disk_reserve": -1 }),
            json!({ "driver": "on" }),
        ] {
            let result = serde_json::from_value::<Settings>(hostile.clone());
            assert!(result.is_err(), "{hostile} is no setting");
        }
    }

    #[test]
    fn finds_the_first_address_of_a_network() {
        for (address, bits, want) in [
            ("192.168.1.20", 24, "192.168.1.0/24"),
            ("10.9.8.7", 9, "10.0.0.0/9"),
            ("10.9.8.7", 0, "0.0.0.0/0"),
            ("100.64.0.9", 32, "100.64.0.9/32"),
            ("fd00:1234::9", 64, "fd00:1234::/64"),
            ("fd00:1234::9", 0, "::/0"),
            ("fd00:1234::9", 128, "fd00:1234::9/128"),
        ] {
            let network = Network::new(address.parse().unwrap(), bits);
            assert_eq!(network.to_string(), want);
            assert_eq!(want.parse(), Ok(network));
        }
    }
}
