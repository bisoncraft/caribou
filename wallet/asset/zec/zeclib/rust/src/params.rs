// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//! The parameters of the Sapling output circuit, which a payment to a Sapling
//! receiver proves its outputs with.

use std::sync::OnceLock;

use sapling::circuit::OutputParameters;

use crate::error::WalletError;

/// The size of the Sapling output parameters file.
const OUTPUT_PARAMS_BYTES: usize = 3_592_860;

/// The BLAKE2b-512 hash of the whole Sapling output parameters file, its
/// trailing transcript included: `SAPLING_OUTPUT_HASH` of zcash_proofs 0.31.0
/// (lib.rs:51), which `b2sum` of the file gives as well.
const OUTPUT_PARAMS_HASH: &str = "657e3d38dbb5cb5e7dd2970e8b03d69b4787dd907285b5a7f0790dcc8072f60bf593b32cc2d1c030e00ff5ae64bf84c5c3beb84ddc841d48264b4a171744d028";

/// The parsed output parameters, or why they could not be had. Loaded once,
/// at the first payment that proves a Sapling output.
static OUTPUT_PARAMS: OnceLock<Result<OutputParameters, String>> = OnceLock::new();

/// Returns the Sapling output parameters, loading them on the first call.
///
/// The bytes come from the wagyu-zcash-parameters-6 crate, whose checksum
/// Cargo.lock pins. The whole file, its trailing transcript included, is
/// hashed and compared with the hash zcash_proofs pins, and only then is it
/// read without checking each curve point's encoding. zcash_proofs'
/// `parse_parameters` makes the same unchecked read, but reads first and
/// then drains the transcript and checks the hash; checking first keeps an
/// unverified file from being parsed at all. A failure is kept as well, so
/// it is not retried: the bytes are compiled in and do not change.
pub(crate) fn output_parameters() -> Result<&'static OutputParameters, WalletError> {
    OUTPUT_PARAMS
        .get_or_init(|| load(&wagyu_zcash_parameters_6::load_partial_parameters()))
        .as_ref()
        .map_err(|e| WalletError::Internal {
            message: format!("the Sapling output parameters: {e}"),
        })
}

/// Checks and parses the bytes of a Sapling output parameters file.
fn load(bytes: &[u8]) -> Result<OutputParameters, String> {
    if bytes.len() != OUTPUT_PARAMS_BYTES {
        return Err(format!(
            "the file is {} bytes, not {OUTPUT_PARAMS_BYTES}",
            bytes.len()
        ));
    }
    let hash = blake2b_simd::Params::new().hash_length(64).hash(bytes);
    if hash.to_hex().as_str() != OUTPUT_PARAMS_HASH {
        return Err(format!("the file's hash is {}", hash.to_hex()));
    }
    OutputParameters::read(bytes, false).map_err(|e| format!("parsing: {e}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The compiled-in file passes the checks and parses; a changed byte,
    /// in the transcript at the end that parsing does not read, or a short
    /// file, does not.
    #[test]
    fn the_output_parameters_are_checked() {
        let bytes = wagyu_zcash_parameters_6::load_partial_parameters();
        let start = std::time::Instant::now();
        assert!(load(&bytes).is_ok());
        eprintln!(
            "loading the Sapling output parameters took {:?}",
            start.elapsed()
        );
        let mut changed = bytes.clone();
        *changed.last_mut().unwrap() ^= 1;
        assert!(load(&changed).err().unwrap().contains("hash"));
        assert!(
            load(&bytes[..bytes.len() - 1])
                .err()
                .unwrap()
                .contains("bytes")
        );
        assert!(output_parameters().is_ok());
    }
}
