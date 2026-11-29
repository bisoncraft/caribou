// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//! The transactions the wallet created that still wait to be mined.

use super::Wallet;
use crate::error::{WalletError, guard};

/// A transaction the wallet created that is neither mined nor expired.
#[derive(Debug, PartialEq, Eq, uniffi::Record)]
pub struct UnminedTransaction {
    /// The transaction ID in the byte order of the wire.
    pub txid: Vec<u8>,
    /// The serialized transaction.
    pub raw: Vec<u8>,
    /// The last height at which the transaction can be mined. Zero means it
    /// does not expire.
    pub expiry_height: u32,
}

#[uniffi::export]
impl Wallet {
    /// Lists the transactions this wallet created that are not mined and not
    /// expired, oldest first, for rebroadcast.
    ///
    /// A transaction counts as expired once the greatest scanned height is at
    /// or above its expiry height and the transaction is not recorded as
    /// mined: the rule of `expired_unmined` in the history. The greatest
    /// scanned height does not prove that every lower block was scanned. The
    /// chain tip the server reported is not used, so a server that reports
    /// a tip far ahead does not drop a transaction from the list. In the
    /// other direction, while the scan lags the real chain, a transaction
    /// already past its expiry stays listed and can be sent again, which
    /// nodes refuse. Before any block is scanned every unmined transaction is
    /// listed. A transaction that was mined in a block the wallet has not
    /// scanned is still listed.
    pub fn rebroadcast_inventory(&self) -> Result<Vec<UnminedTransaction>, WalletError> {
        guard(|| {
            let _db = self.db();
            let reader = self.reader();
            let mut stmt = reader
                .prepare_cached(
                    "SELECT txid, raw, expiry_height FROM transactions
                     WHERE created IS NOT NULL
                       AND mined_height IS NULL
                       AND raw IS NOT NULL
                       AND (expiry_height IS NULL
                            OR NOT expiry_height BETWEEN 1 AND
                                   IFNULL((SELECT MAX(height) FROM blocks), 0))
                     ORDER BY id_tx",
                )
                .map_err(WalletError::database)?;
            let rows = stmt
                .query_map([], |row| {
                    Ok(UnminedTransaction {
                        txid: row.get(0)?,
                        raw: row.get(1)?,
                        expiry_height: row.get::<_, Option<u32>>(2)?.unwrap_or(0),
                    })
                })
                .map_err(WalletError::database)?;
            rows.collect::<Result<Vec<_>, _>>()
                .map_err(WalletError::database)
        })
    }
}
