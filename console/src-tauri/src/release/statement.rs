// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The two halves of a release signature, Ed25519 and ML-DSA-87: statements in the
//! compact form `<header>.<payload>.<signature>`, three base64url parts with no
//! padding.

use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use desktop::crypto;
use openssl::hash::{MessageDigest, hash};
use openssl::pkey::KeyType;
use serde::Deserialize;

/// One half of a release signature.
pub struct Half<'a> {
    pub algorithm: &'a str,
    /// The field of the manifest that holds the statements.
    pub field: &'a str,
    key_type: KeyType,
    /// The raw public keys that sign releases, by key id.
    keys: &'a [(&'a str, &'a [u8])],
}

const ED25519_KEY: [u8; 32] = [
    0xc2, 0x09, 0x03, 0x89, 0x11, 0x9a, 0xe0, 0x3d, 0x27, 0x92, 0x17, 0x05, 0x04, 0xbf, 0x35, 0x94,
    0xae, 0xc4, 0x3c, 0x25, 0x33, 0x5c, 0xb4, 0x99, 0x06, 0xb9, 0xfb, 0x77, 0x0b, 0x52, 0x6e, 0x95,
];

const ED25519: Half = Half {
    algorithm: "Ed25519",
    field: "ed25519_signature",
    key_type: KeyType::ED25519,
    keys: &[("1", &ED25519_KEY)],
};

const ML_DSA: Half = Half {
    algorithm: "ML-DSA-87",
    field: "ml_dsa_signature",
    key_type: KeyType::ML_DSA_87,
    keys: &[("1", include_bytes!("ml_dsa_87.pub"))],
};

/// An update needs a valid statement of each half.
pub const HALVES: [Half; 2] = [ED25519, ML_DSA];

const TYPE: &str = "synnax-release";

/// Why a release file has no valid statement of one half. A later variant is a closer
/// miss.
#[derive(Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Error {
    /// The manifest has no statement for the file.
    Missing,
    /// No statement is signed with a key that this Console trusts.
    Untrusted,
    /// A statement with a trusted key is malformed or its signature is not valid.
    Invalid,
    /// A validly signed statement names another file, version, or hash.
    Mismatch,
}

impl Error {
    /// Describes the error for a person. The algorithm is that of the half.
    pub fn describe(&self, algorithm: &str) -> String {
        match self {
            Self::Missing => format!(
                "The update has no {algorithm} signature. The release can be older than \
                 {algorithm} signatures. Install it by hand."
            ),
            Self::Untrusted => {
                format!("The {algorithm} signature of the update uses an unknown key.")
            }
            Self::Invalid => format!("The {algorithm} signature of the update is not valid."),
            Self::Mismatch => {
                format!("The {algorithm} signature of the update is for another file or version.")
            }
        }
    }
}

/// The file that a statement must match.
pub struct File<'a> {
    pub name: &'a str,
    pub version: &'a str,
    pub bytes: &'a [u8],
}

#[derive(Deserialize)]
struct Header {
    alg: String,
    kid: String,
    typ: String,
}

#[derive(Deserialize)]
struct Payload {
    file: String,
    version: String,
    sha512: String,
}

/// Passes when one statement in statements, one per line, is validly signed with a key
/// of the half and names the file, its version, and its SHA-512 hash. Statements with
/// an unknown key id are skipped.
pub fn verify(statements: &str, half: &Half, file: &File) -> Result<(), Error> {
    let sha512 = hash(MessageDigest::sha512(), file.bytes).expect("OpenSSL has SHA-512");
    let mut closest = Error::Missing;
    for statement in statements.lines().map(str::trim).filter(|s| !s.is_empty()) {
        match check(statement, half, file, &sha512) {
            Ok(()) => return Ok(()),
            Err(err) => closest = closest.max(err),
        }
    }
    Err(closest)
}

fn check(statement: &str, half: &Half, file: &File, sha512: &[u8]) -> Result<(), Error> {
    let mut parts = statement.split('.');
    let (Some(header), Some(payload), Some(signature), None) =
        (parts.next(), parts.next(), parts.next(), parts.next())
    else {
        return Err(Error::Untrusted);
    };
    let header: Header = decode_json(header).ok_or(Error::Untrusted)?;
    let Some((_, key)) = half.keys.iter().find(|(kid, _)| *kid == header.kid) else {
        return Err(Error::Untrusted);
    };
    if header.alg != half.algorithm || header.typ != TYPE {
        return Err(Error::Invalid);
    }
    let signed = &statement[..statement.len() - signature.len() - 1];
    let signature = URL_SAFE_NO_PAD
        .decode(signature)
        .map_err(|_| Error::Invalid)?;
    if !crypto::verify(half.key_type, key, signed.as_bytes(), &signature)
        .map_err(|_| Error::Invalid)?
    {
        return Err(Error::Invalid);
    }
    let payload: Payload = decode_json(payload).ok_or(Error::Invalid)?;
    let hash = URL_SAFE_NO_PAD
        .decode(payload.sha512)
        .map_err(|_| Error::Invalid)?;
    if payload.file != file.name || payload.version != file.version || hash != sha512 {
        return Err(Error::Mismatch);
    }
    Ok(())
}

fn decode_json<T: for<'de> Deserialize<'de>>(part: &str) -> Option<T> {
    serde_json::from_slice(&URL_SAFE_NO_PAD.decode(part).ok()?).ok()
}

#[cfg(test)]
pub mod tests {
    // Another library than the one that checks makes the signatures.
    use aws_lc_rs::digest::{SHA512, digest};
    use aws_lc_rs::signature::{Ed25519KeyPair, KeyPair, ML_DSA_87_SIGNING, PqdsaKeyPair};
    use base64::engine::general_purpose::STANDARD;
    use serde_json::json;

    use super::*;

    const BYTES: &[u8] = b"the update bundle";
    const FILE: File = File {
        name: "Synnax.app.tar.gz",
        version: "0.63.0-2",
        bytes: BYTES,
    };

    fn encode(value: &serde_json::Value) -> String {
        URL_SAFE_NO_PAD.encode(serde_json::to_vec(value).unwrap())
    }

    fn header(kid: &str) -> serde_json::Value {
        json!({"alg": ML_DSA.algorithm, "kid": kid, "typ": TYPE})
    }

    fn payload(file: &str, version: &str, bytes: &[u8]) -> serde_json::Value {
        let sha512 = URL_SAFE_NO_PAD.encode(digest(&SHA512, bytes));
        json!({"file": file, "version": version, "sha512": sha512})
    }

    enum Pair {
        Ed25519(Ed25519KeyPair),
        MlDsa(PqdsaKeyPair),
    }

    fn sign(pair: &Pair, header: &serde_json::Value, payload: &serde_json::Value) -> String {
        let input = format!("{}.{}", encode(header), encode(payload));
        let signature = match pair {
            Pair::Ed25519(pair) => pair.sign(input.as_bytes()).as_ref().to_vec(),
            Pair::MlDsa(pair) => {
                let mut signature = vec![0; ML_DSA_87_SIGNING.signature_len()];
                pair.sign(input.as_bytes(), &mut signature).unwrap();
                signature
            }
        };
        format!("{input}.{}", URL_SAFE_NO_PAD.encode(signature))
    }

    fn valid(pair: &Pair, kid: &str) -> String {
        sign(pair, &header(kid), &payload(FILE.name, FILE.version, BYTES))
    }

    /// The keys of one half, which this repository does not trust.
    pub struct Keys {
        half: Half<'static>,
        pair: Pair,
        public: Vec<u8>,
    }

    impl Keys {
        fn new() -> Self {
            Self::ml_dsa()
        }

        pub fn ml_dsa() -> Self {
            let pair = PqdsaKeyPair::generate(&ML_DSA_87_SIGNING).unwrap();
            let public = pair.public_key().as_ref().to_vec();
            Self {
                half: ML_DSA,
                pair: Pair::MlDsa(pair),
                public,
            }
        }

        pub fn ed25519() -> Self {
            let pair = Ed25519KeyPair::generate().unwrap();
            let public = pair.public_key().as_ref().to_vec();
            Self {
                half: ED25519,
                pair: Pair::Ed25519(pair),
                public,
            }
        }

        pub fn trusted(&self, kid: &'static str) -> Vec<(&'static str, &[u8])> {
            vec![(kid, self.public.as_slice())]
        }

        /// Returns the half with trusted in place of the keys of the releases.
        pub fn half<'a>(&self, trusted: &'a [(&'a str, &'a [u8])]) -> Half<'a> {
            Half {
                keys: trusted,
                ..self.half
            }
        }

        /// Returns a valid statement of the file with key id 1.
        pub fn statement(&self, file: &File) -> String {
            let header = json!({"alg": self.half.algorithm, "kid": "1", "typ": TYPE});
            let payload = payload(file.name, file.version, file.bytes);
            sign(&self.pair, &header, &payload)
        }
    }

    fn verify(statements: &str, keys: &[(&str, &[u8])], file: &File) -> Result<(), Error> {
        super::verify(statements, &Half { keys, ..ML_DSA }, file)
    }

    #[test]
    fn trusts_the_ed25519_key_of_the_core() {
        let key = "wgkDiRGa4D0nkhcFBL81lK7EPCUzXLSZBrn7dwtSbpU=";
        assert_eq!(ED25519.keys, [("1", &*STANDARD.decode(key).unwrap())]);
    }

    #[test]
    fn checks_the_statement_of_each_half_with_its_own_algorithm() {
        let halves = [Keys::ed25519(), Keys::ml_dsa()];
        for signer in &halves {
            let statement = signer.statement(&FILE);
            for checker in &halves {
                let trusted = checker.trusted("1");
                let result = super::verify(&statement, &checker.half(&trusted), &FILE);
                let same = signer.half.algorithm == checker.half.algorithm;
                let want = if same { Ok(()) } else { Err(Error::Invalid) };
                assert_eq!(result, want, "{}", checker.half.algorithm);
            }
        }
    }

    #[test]
    fn rejects_a_changed_or_foreign_ed25519_statement() {
        let (keys, other) = (Keys::ed25519(), Keys::ed25519());
        let trusted = keys.trusted("1");
        let half = keys.half(&trusted);
        let statement = keys.statement(&FILE);
        let (signed, signature) = statement.rsplit_once('.').unwrap();
        let mut signature = URL_SAFE_NO_PAD.decode(signature).unwrap();
        signature[0] ^= 1;
        let changed = format!("{signed}.{}", URL_SAFE_NO_PAD.encode(signature));
        for statement in [changed, format!("{signed}."), other.statement(&FILE)] {
            let result = super::verify(&statement, &half, &FILE);
            assert_eq!(result, Err(Error::Invalid), "{statement}");
        }
        let bytes = b"another bundle";
        let result = super::verify(&statement, &half, &File { bytes, ..FILE });
        assert_eq!(result, Err(Error::Mismatch));
    }

    #[test]
    fn passes_a_valid_statement() {
        let keys = Keys::new();
        let statement = valid(&keys.pair, "1");
        assert_eq!(verify(&statement, &keys.trusted("1"), &FILE), Ok(()));
    }

    #[test]
    fn rejects_a_signature_of_another_key() {
        let keys = Keys::new();
        let other = Keys::new();
        let statement = valid(&other.pair, "1");
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn rejects_a_signature_of_another_length() {
        let keys = Keys::new();
        let statement = valid(&keys.pair, "1");
        let (signed, signature) = statement.rsplit_once('.').unwrap();
        let signature = URL_SAFE_NO_PAD.decode(signature).unwrap();
        let longer = [signature.as_slice(), &[0]].concat();
        for signature in [&[], &signature[..signature.len() - 1], &longer] {
            let statement = format!("{signed}.{}", URL_SAFE_NO_PAD.encode(signature));
            assert_eq!(
                verify(&statement, &keys.trusted("1"), &FILE),
                Err(Error::Invalid),
                "{}",
                signature.len()
            );
        }
    }

    #[test]
    fn rejects_a_changed_payload() {
        let keys = Keys::new();
        let statement = valid(&keys.pair, "1");
        let parts: Vec<&str> = statement.split('.').collect();
        let forged = encode(&payload(FILE.name, "0.64.0", BYTES));
        let statement = format!("{}.{forged}.{}", parts[0], parts[2]);
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn rejects_a_malformed_trusted_statement() {
        let keys = Keys::new();
        let header = encode(&header("1"));
        for statement in [format!("{header}.e30"), format!("{header}.e30.!!!")] {
            assert!(
                verify(&statement, &keys.trusted("1"), &FILE).is_err(),
                "{statement}"
            );
        }
        assert_eq!(
            verify(&format!("{header}.e30.AAAA"), &keys.trusted("1"), &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn rejects_another_algorithm_or_type() {
        let keys = Keys::new();
        let body = payload(FILE.name, FILE.version, BYTES);
        for header in [
            json!({"alg": "ML-DSA-44", "kid": "1", "typ": TYPE}),
            json!({"alg": ML_DSA.algorithm, "kid": "1", "typ": "JWT"}),
        ] {
            let statement = sign(&keys.pair, &header, &body);
            assert_eq!(
                verify(&statement, &keys.trusted("1"), &FILE),
                Err(Error::Invalid)
            );
        }
    }

    #[test]
    fn skips_a_statement_with_an_untrusted_key_id() {
        let keys = Keys::new();
        let statement = valid(&keys.pair, "2");
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Untrusted)
        );
    }

    #[test]
    fn rejects_a_statement_for_another_file() {
        let keys = Keys::new();
        let statement = sign(
            &keys.pair,
            &header("1"),
            &payload("Synnax_0.63.0-2_x64-setup.exe", FILE.version, BYTES),
        );
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Mismatch)
        );
    }

    #[test]
    fn rejects_a_statement_for_another_version() {
        let keys = Keys::new();
        let statement = sign(
            &keys.pair,
            &header("1"),
            &payload(FILE.name, "0.62.0", BYTES),
        );
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Mismatch)
        );
    }

    #[test]
    fn rejects_a_statement_for_other_bytes() {
        let keys = Keys::new();
        let statement = sign(
            &keys.pair,
            &header("1"),
            &payload(FILE.name, FILE.version, b"another bundle"),
        );
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Mismatch)
        );
    }

    #[test]
    fn rejects_a_payload_with_a_missing_field() {
        let keys = Keys::new();
        let statement = sign(
            &keys.pair,
            &header("1"),
            &json!({"file": FILE.name, "version": FILE.version}),
        );
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn rejects_no_statements() {
        let keys = Keys::new();
        for statements in ["", "\n  \n"] {
            assert_eq!(
                verify(statements, &keys.trusted("1"), &FILE),
                Err(Error::Missing)
            );
        }
    }

    #[test]
    fn rejects_a_payload_whose_hash_is_not_base64() {
        let keys = Keys::new();
        let statement = sign(
            &keys.pair,
            &header("1"),
            &json!({"file": FILE.name, "version": FILE.version, "sha512": "!!!"}),
        );
        assert_eq!(
            verify(&statement, &keys.trusted("1"), &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn describes_each_error() {
        let errors = [
            Error::Missing,
            Error::Untrusted,
            Error::Invalid,
            Error::Mismatch,
        ];
        let messages: Vec<String> = errors.iter().map(|e| e.describe("Ed25519")).collect();
        assert!(messages[0].contains("Install it by hand"));
        for (i, message) in messages.iter().enumerate() {
            assert!(message.starts_with("The "), "{message}");
            assert!(message.contains("Ed25519"), "{message}");
            assert!(!messages[..i].contains(message), "{message}");
        }
    }

    #[test]
    fn passes_when_one_of_several_statements_is_valid() {
        let old = Keys::new();
        let new = Keys::new();
        let statements = format!("{}\n{}\n", valid(&old.pair, "1"), valid(&new.pair, "2"));
        assert_eq!(verify(&statements, &new.trusted("2"), &FILE), Ok(()));
        assert_eq!(verify(&statements, &old.trusted("1"), &FILE), Ok(()));
    }

    #[test]
    fn reports_the_closest_miss_of_several_statements() {
        let keys = Keys::new();
        let mismatch = sign(
            &keys.pair,
            &header("1"),
            &payload("other", FILE.version, BYTES),
        );
        let statements = format!("{}\n{mismatch}\n{}", valid(&keys.pair, "9"), "a.b.c");
        assert_eq!(
            verify(&statements, &keys.trusted("1"), &FILE),
            Err(Error::Mismatch)
        );
    }

    #[test]
    fn trusts_only_the_release_keys() {
        let keys = Keys::new();
        assert_eq!(
            verify(&valid(&keys.pair, "1"), ML_DSA.keys, &FILE),
            Err(Error::Invalid)
        );
    }

    #[test]
    fn uses_the_openssl_of_this_repository() {
        // Cargo can take the openssl-src of crates.io in its place without a word.
        assert!(openssl::version::version().starts_with("OpenSSL 3.5.10 "));
    }

    /// Runs a spec again in a process whose OPENSSL_CONF removes every algorithm.
    #[test]
    fn ignores_the_openssl_settings_of_the_system() {
        let dir = tempfile::tempdir().unwrap();
        let config = dir.path().join("openssl.cnf");
        std::fs::write(
            &config,
            "openssl_conf = a\n[a]\nalg_section = b\n[b]\ndefault_properties = provider=none\n",
        )
        .unwrap();
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "release::statement::tests::passes_a_valid_statement",
            ])
            .env("OPENSSL_CONF", config)
            .output()
            .unwrap();
        let text = String::from_utf8_lossy(&output.stdout);
        assert!(
            output.status.success() && text.contains("1 passed"),
            "{text}"
        );
    }
}
