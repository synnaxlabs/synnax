// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The TLS algorithms of the Console, all from OpenSSL.

use std::io;
use std::path::Path;
use std::sync::LazyLock;

use openssl::error::ErrorStack;
use openssl::pkey::{KeyType, PKey};
use openssl::sign::Verifier;
// Only its features matter here: see Cargo.toml.
use reqwest as _;
use rustls::SignatureScheme;
use rustls::crypto::{CryptoProvider, WebPkiSupportedAlgorithms};
use rustls::pki_types::{
    AlgorithmIdentifier, InvalidSignature, SignatureVerificationAlgorithm, alg_id,
};

use crate::fips;

type Algorithm = &'static dyn SignatureVerificationAlgorithm;
type Mapping = (SignatureScheme, &'static [Algorithm]);

/// Loads the FIPS module from its folder in dir, and makes OpenSSL the TLS of a caller
/// that names no other, such as the updater plugin. Nothing may use OpenSSL before it
/// ends. Program is as for [`fips::setup`].
pub fn load(dir: &Path, program: &Path) -> io::Result<()> {
    fips::load(&fips::setup(dir, program)?)?;
    // The updater plugin panics when the process has no default.
    let _ = default_provider().install_default();
    Ok(())
}

/// Returns the default provider: the one of rustls-openssl, which has no ML-DSA, with
/// ML-DSA certificates added.
pub fn default_provider() -> CryptoProvider {
    CryptoProvider {
        signature_verification_algorithms: WebPkiSupportedAlgorithms {
            all: &ALGORITHMS,
            mapping: &MAPPINGS,
        },
        ..rustls_openssl::default_provider()
    }
}

/// Returns the CNSA 2.0 provider: ML-KEM-1024 key exchange and the
/// TLS_AES_256_GCM_SHA384 suite only.
pub fn cnsa2_provider() -> CryptoProvider {
    CryptoProvider {
        cipher_suites: vec![rustls_openssl::cipher_suite::TLS13_AES_256_GCM_SHA384],
        kx_groups: vec![rustls_openssl::kx_group::MLKEM1024],
        ..default_provider()
    }
}

static ALGORITHMS: LazyLock<Vec<Algorithm>> = LazyLock::new(|| {
    let mut all = rustls_openssl::default_provider()
        .signature_verification_algorithms
        .all
        .to_vec();
    all.extend(ML_DSA.iter().flat_map(|(_, algorithms)| *algorithms));
    all
});

static MAPPINGS: LazyLock<Vec<Mapping>> = LazyLock::new(|| {
    let mut mapping = rustls_openssl::default_provider()
        .signature_verification_algorithms
        .mapping
        .to_vec();
    mapping.extend(ML_DSA);
    mapping
});

const ML_DSA: &[Mapping] = &[
    (
        SignatureScheme::ML_DSA_44,
        &[&MlDsa {
            key: KeyType::ML_DSA_44,
            id: alg_id::ML_DSA_44,
        }],
    ),
    (
        SignatureScheme::ML_DSA_65,
        &[&MlDsa {
            key: KeyType::ML_DSA_65,
            id: alg_id::ML_DSA_65,
        }],
    ),
    (
        SignatureScheme::ML_DSA_87,
        &[&MlDsa {
            key: KeyType::ML_DSA_87,
            id: alg_id::ML_DSA_87,
        }],
    ),
];

#[derive(Debug)]
struct MlDsa {
    key: KeyType,
    id: AlgorithmIdentifier,
}

impl SignatureVerificationAlgorithm for MlDsa {
    fn public_key_alg_id(&self) -> AlgorithmIdentifier {
        self.id
    }

    fn signature_alg_id(&self) -> AlgorithmIdentifier {
        self.id
    }

    fn verify_signature(
        &self,
        public_key: &[u8],
        message: &[u8],
        signature: &[u8],
    ) -> Result<(), InvalidSignature> {
        match verify(self.key, public_key, message, signature) {
            Ok(true) => Ok(()),
            Ok(false) | Err(_) => Err(InvalidSignature),
        }
    }

    /// As for the other algorithms, true when OpenSSL takes only FIPS algorithms.
    fn fips(&self) -> bool {
        rustls_openssl::default_provider()
            .signature_verification_algorithms
            .fips()
    }
}

/// Returns true when signature is the signature of message with the raw public key of
/// the key type, which is Ed25519 or ML-DSA.
pub fn verify(
    key_type: KeyType,
    public_key: &[u8],
    message: &[u8],
    signature: &[u8],
) -> Result<bool, ErrorStack> {
    let key = PKey::public_key_from_raw_bytes_ex(None, key_type, None, public_key)?;
    Verifier::new_without_digest(&key)?.verify_oneshot(signature, message)
}

#[cfg(test)]
mod tests {
    use ::aws_lc_rs::signature::{
        KeyPair, ML_DSA_44_SIGNING, ML_DSA_65_SIGNING, ML_DSA_87_SIGNING, PqdsaKeyPair,
        PqdsaSigningAlgorithm,
    };
    use rustls::crypto::aws_lc_rs;

    use super::*;

    // AWS-LC was the library before OpenSSL. A certificate that it took stays valid.
    #[test]
    fn checks_each_signature_that_aws_lc_checks() {
        let schemes = default_provider()
            .signature_verification_algorithms
            .supported_schemes();
        for scheme in aws_lc_rs::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
        {
            assert!(schemes.contains(&scheme), "{scheme:?}");
        }
    }

    /// A signature of [`MESSAGE`] by AWS-LC, with the public key of its signer.
    struct Signed {
        public_key: Vec<u8>,
        signature: Vec<u8>,
    }

    const MESSAGE: &[u8] = b"message";

    fn sign(level: &'static PqdsaSigningAlgorithm) -> Signed {
        let pair = PqdsaKeyPair::generate(level).unwrap();
        let mut signature = vec![0; level.signature_len()];
        pair.sign(MESSAGE, &mut signature).unwrap();
        Signed {
            public_key: pair.public_key().as_ref().to_vec(),
            signature,
        }
    }

    const LEVELS: [(SignatureScheme, &PqdsaSigningAlgorithm); 3] = [
        (SignatureScheme::ML_DSA_44, &ML_DSA_44_SIGNING),
        (SignatureScheme::ML_DSA_65, &ML_DSA_65_SIGNING),
        (SignatureScheme::ML_DSA_87, &ML_DSA_87_SIGNING),
    ];

    /// Returns the algorithm that the provider uses for the scheme.
    fn algorithm(scheme: SignatureScheme) -> Algorithm {
        let algorithms = default_provider().signature_verification_algorithms;
        let mapping = algorithms.mapping.iter().find(|(s, _)| *s == scheme);
        let [algorithm] = mapping.unwrap().1 else {
            panic!("{scheme:?} has more than one algorithm");
        };
        *algorithm
    }

    #[test]
    fn takes_an_ml_dsa_signature_of_the_message_only() {
        for (scheme, level) in LEVELS {
            let Signed {
                public_key,
                signature,
            } = sign(level);
            let verify = |message: &[u8], signature: &[u8]| {
                algorithm(scheme).verify_signature(&public_key, message, signature)
            };
            assert!(verify(MESSAGE, &signature).is_ok(), "{scheme:?}");
            assert!(verify(b"massage", &signature).is_err(), "{scheme:?}");
            for changed in [0, signature.len() / 2, signature.len() - 1] {
                let mut signature = signature.clone();
                signature[changed] ^= 1;
                assert!(verify(MESSAGE, &signature).is_err(), "{scheme:?} {changed}");
            }
            let short = &signature[..signature.len() - 1];
            assert!(verify(MESSAGE, short).is_err(), "{scheme:?}");
            assert!(verify(MESSAGE, &[]).is_err(), "{scheme:?}");
        }
    }

    #[test]
    fn refuses_an_ml_dsa_signature_of_another_key() {
        for (scheme, level) in LEVELS {
            let (signed, other) = (sign(level), sign(level));
            let verify =
                |key: &[u8]| algorithm(scheme).verify_signature(key, MESSAGE, &signed.signature);
            assert!(verify(&other.public_key).is_err(), "{scheme:?}");
            assert!(verify(&signed.public_key[1..]).is_err(), "{scheme:?}");
            assert!(verify(&[]).is_err(), "{scheme:?}");
        }
    }

    #[test]
    fn refuses_an_ml_dsa_key_and_signature_of_another_level() {
        for (scheme, level) in LEVELS {
            let own = sign(level);
            for (other_scheme, other_level) in LEVELS {
                if other_scheme == scheme {
                    continue;
                }
                let other = sign(other_level);
                for (key, signature) in [
                    (&other.public_key, &other.signature),
                    (&own.public_key, &other.signature),
                    (&other.public_key, &own.signature),
                ] {
                    let verified = algorithm(scheme).verify_signature(key, MESSAGE, signature);
                    assert!(verified.is_err(), "{scheme:?} took {other_scheme:?}");
                }
            }
        }
    }

    // webpki picks the algorithm of a certificate by these identifiers.
    #[test]
    fn names_the_level_of_each_ml_dsa_algorithm() {
        for (scheme, id) in [
            (SignatureScheme::ML_DSA_44, alg_id::ML_DSA_44),
            (SignatureScheme::ML_DSA_65, alg_id::ML_DSA_65),
            (SignatureScheme::ML_DSA_87, alg_id::ML_DSA_87),
        ] {
            assert_eq!(algorithm(scheme).public_key_alg_id(), id);
            assert_eq!(algorithm(scheme).signature_alg_id(), id);
        }
    }
}
