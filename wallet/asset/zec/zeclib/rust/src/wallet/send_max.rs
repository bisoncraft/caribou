// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//! Sending everything an account can spend in one transaction.
//!
//! librustzcash's `propose_send_max_transfer` spends shielded notes only,
//! and an ordinary proposal needs an amount, which a fee that depends on the
//! inputs makes unknowable in advance. So the proposal is built here from the
//! inputs themselves: the eligible inputs, as the selector's own queries list
//! them, capped to what one transaction takes; the ZIP 317 fee of exactly
//! those inputs and the one payment; no change; and an amount of the inputs
//! less the fee.

use std::collections::BTreeMap;

use nonempty::NonEmpty;
use zcash_client_backend::{
    data_api::{NoteRetention, ReceivedNotes, WalletRead},
    fees::{StandardFeeRule, TransactionBalance},
    proposal::{Proposal, ShieldedInputs},
    wallet::{Note, ReceivedNote},
};
use zcash_client_sqlite::{AccountUuid, ReceivedNoteId};
use zcash_primitives::transaction::fees::{
    FeeRule,
    transparent::{InputSize, InputView},
};
use zcash_protocol::{
    consensus::{BlockHeight, NetworkUpgrade, Parameters},
    memo::MemoBytes,
    value::Zatoshis,
};
use zip321::{Payment, TransactionRequest};

use super::{
    Db, Wallet, confirmations_policy, parse_account, secret_seed,
    send::{
        MAX_IRONWOOD_ACTIONS, SendResult, check_proposal, eligible_inputs, ironwood_bundle_version,
        parse_memo, sapling_outputs,
    },
};
use crate::{
    error::{WalletError, guard},
    recipient::{PaidPool, Recipient, resolve_recipient},
};

/// The most transparent inputs one transaction spends: the cap that input
/// selection applies by default, 10% of the 2,000,000 bytes of a block at 150
/// bytes per P2PKH input (`shielding_max_inputs` with
/// `DEFAULT_SHIELDING_BLOCK_SPACE_PERCENT` in zcash_client_backend). It is the
/// selector's choice, not a rule of the chain.
pub(crate) const TRANSPARENT_INPUT_CAP: usize = 1_333;

/// Spendable funds that one send max transaction could not take, because of
/// the limits on its inputs. Another transaction can send them now.
///
/// It counts only inputs a send could select and the transaction did not
/// take. Funds no send selects are not in it: Ironwood notes and transparent
/// outputs of 5,000 zatoshis or less, which cost at least their value to
/// spend, and transparent coinbase outputs. After a send max that leaves
/// nothing behind, the account's balance can therefore still be above zero.
#[derive(Debug, Default, PartialEq, Eq, uniffi::Record)]
pub struct LeftBehind {
    /// The number and value, in zatoshis, of the spendable transparent
    /// outputs beyond the 1,333 one transaction spends. The smallest ones are
    /// left.
    pub transparent_count: u64,
    pub transparent_value: u64,
    /// The number and value of the spendable Ironwood notes beyond what the
    /// wallet's limit of shielded actions allows, with the two Sapling
    /// outputs of a payment to a Sapling receiver counted. The smallest ones
    /// are left.
    pub note_count: u64,
    pub note_value: u64,
}

/// The result of [`Wallet::estimate_send_max`].
#[derive(Debug, PartialEq, Eq, uniffi::Record)]
pub struct SendMaxEstimate {
    /// The amount the recipient would get and the fee, in zatoshis.
    pub amount: u64,
    pub fee: u64,
    /// The address the payment would name and the pool it would land in.
    pub paid_address: String,
    pub paid_pool: PaidPool,
    pub left_behind: LeftBehind,
}

/// The result of [`Wallet::send_max`].
#[derive(Debug, uniffi::Record)]
pub struct SendMaxResult {
    /// The created transactions, the fee and the paid address, as for a
    /// send.
    pub result: SendResult,
    /// The amount the recipient gets, in zatoshis.
    pub amount: u64,
    pub left_behind: LeftBehind,
}

/// Keeps the Ironwood notes of a [`ReceivedNotes`] and drops the others.
struct IronwoodOnly;

impl NoteRetention<ReceivedNoteId> for IronwoodOnly {
    fn should_retain_sapling(&self, _: &ReceivedNote<ReceivedNoteId, sapling::Note>) -> bool {
        false
    }
    fn should_retain_orchard(&self, _: &ReceivedNote<ReceivedNoteId, orchard::Note>) -> bool {
        false
    }
    fn should_retain_ironwood(&self, _: &ReceivedNote<ReceivedNoteId, orchard::Note>) -> bool {
        true
    }
}

/// Sorts `items` by value, largest first, keeping the given order among equal
/// values, and splits off all but the first `keep`. Returns the kept items
/// and the count and value of the rest.
pub(crate) fn keep_largest<T>(
    mut items: Vec<T>,
    value: impl Fn(&T) -> Zatoshis,
    keep: usize,
) -> Result<(Vec<T>, u64, Zatoshis), WalletError> {
    items.sort_by_key(|item| std::cmp::Reverse(value(item)));
    let rest = items.split_off(keep.min(items.len()));
    let rest_value = sum(rest.iter().map(&value))?;
    Ok((items, rest.len() as u64, rest_value))
}

fn sum(mut values: impl Iterator<Item = Zatoshis>) -> Result<Zatoshis, WalletError> {
    values.try_fold(Zatoshis::ZERO, |acc, v| {
        (acc + v).ok_or_else(|| WalletError::Send {
            message: "the input values overflow".into(),
        })
    })
}

/// The number of notes a send max spends of `notes`: the most whose Ironwood
/// actions, as `actions` counts them with the padding of the bundle, fit in
/// `budget`, the actions left once the Sapling outputs of the payment are
/// reserved.
fn spends_within(
    notes: usize,
    budget: usize,
    actions: impl Fn(usize) -> Result<usize, WalletError>,
) -> Result<usize, WalletError> {
    let mut spends = notes.min(budget);
    while spends > 0 && actions(spends)? > budget {
        spends -= 1;
    }
    Ok(spends)
}

/// A transparent output as a proposal carries it: without the account it
/// belongs to, as `redact_account_data` in zcash_client_backend makes it.
fn proposal_input(
    o: &zcash_client_backend::wallet::WalletTransparentOutput<AccountUuid>,
) -> zcash_client_backend::wallet::WalletTransparentOutput<()> {
    let input = zcash_client_backend::wallet::WalletTransparentOutput::from_parts(
        o.outpoint().clone(),
        o.txout().clone(),
        o.mined_height(),
        o.recipient_account().map(|_| ()),
        o.recipient_key_scope(),
        None,
    )
    .expect("the output was decoded with a recipient address");
    match o.serialized_size() {
        InputSize::Known(size) => input.with_known_input_size(size),
        InputSize::Unknown(_) => input,
    }
}

/// A send max proposal and what it leaves behind.
struct Built {
    proposal: Proposal<StandardFeeRule, ReceivedNoteId>,
    amount: Zatoshis,
    left_behind: LeftBehind,
}

impl Wallet {
    /// Builds the proposal that sends everything one transaction can take
    /// from the account to `recipient`.
    fn build_send_max(
        &self,
        db: &Db,
        uuid: AccountUuid,
        recipient: &Recipient,
        memo: Option<MemoBytes>,
        min_confirmations: Option<u32>,
    ) -> Result<Built, WalletError> {
        let policy = confirmations_policy(min_confirmations)?;
        self.check_created_settled(db)?;
        let eligible =
            eligible_inputs(db, uuid, policy)?.ok_or_else(|| WalletError::NotSynced {
                message: "the wallet has no chain tip or no scanned anchor".into(),
            })?;
        let target = BlockHeight::from(eligible.target);
        let pays_ironwood = recipient.pool == PaidPool::Ironwood;
        // The Ironwood bundle version is asked for only by a transaction
        // with an Ironwood bundle: a transparent-only send max does not need
        // NU6.3 to be active, as a send with the same inputs does not.
        let ironwood_actions = |spends: usize| -> Result<usize, WalletError> {
            if spends == 0 && !pays_ironwood {
                // No Ironwood bundle at all.
                return Ok(0);
            }
            let version = ironwood_bundle_version(&self.params, target)?;
            orchard::builder::BundleType::DEFAULT
                .num_actions(version.default_flags(), spends, usize::from(pays_ironwood))
                .map_err(|e| WalletError::Send {
                    message: format!("counting the Ironwood actions: {e}"),
                })
        };

        // The transparent outputs, largest first, up to the input cap.
        let (transparent, transparent_count, transparent_value) =
            keep_largest(eligible.transparent, |o| o.value(), TRANSPARENT_INPUT_CAP)?;

        // A payment to a Sapling receiver makes a Sapling bundle of two
        // outputs, which the action limit counts with the Ironwood actions
        // and the fee charges for.
        let sapling = if recipient.pool == PaidPool::Sapling {
            sapling_outputs(1)?
        } else {
            0
        };
        let budget = MAX_IRONWOOD_ACTIONS - sapling;

        // The notes, largest first, as many as the action limit allows with
        // the Sapling outputs reserved. The rest are left behind.
        let notes: Vec<ReceivedNote<ReceivedNoteId, Note>> =
            ReceivedNotes::new(vec![], vec![], eligible.notes.take_ironwood())
                .into_vec(&IronwoodOnly);
        let spends = spends_within(notes.len(), budget, ironwood_actions)?;
        let (notes, note_count, note_value) = keep_largest(notes, |n| n.note().value(), spends)?;
        let actions = ironwood_actions(notes.len())?;

        let fee = StandardFeeRule::Zip317
            .fee_required(
                &self.params,
                target,
                transparent.iter().map(|o| o.serialized_size()),
                recipient.transparent_output_size,
                0,
                sapling,
                0,
                actions,
            )
            .map_err(|e| WalletError::Send {
                message: format!("the fee: {e}"),
            })?;
        let total = (sum(transparent.iter().map(|o| o.value()))?
            + sum(notes.iter().map(|n| n.note().value()))?)
        .ok_or_else(|| WalletError::Send {
            message: "the input values overflow".into(),
        })?;
        // The payment has to be worth sending: at least one zatoshi, and for
        // a transparent receiver the smallest output nodes relay.
        let least = Zatoshis::from_u64(recipient.min_amount().max(1))
            .expect("the minimum is a small amount");
        let required = (fee + least).ok_or_else(|| WalletError::Send {
            message: "the fee overflows".into(),
        })?;
        if total < required {
            return Err(WalletError::InsufficientFunds {
                available: total.into_u64(),
                required: required.into_u64(),
            });
        }
        let amount = (total - fee).expect("the total covers the fee");

        let payment = Payment::new(
            recipient.address.clone(),
            Some(amount),
            memo,
            None,
            None,
            vec![],
        )
        .map_err(|e| WalletError::invalid(format!("payment: {e}")))?;
        let request = TransactionRequest::new(vec![payment])
            .map_err(|e| WalletError::invalid(format!("payment request: {e}")))?;
        let pool = super::send::pool_type(recipient.pool);
        let balance = TransactionBalance::new(vec![], fee).map_err(|e| WalletError::Send {
            message: format!("the balance: {e:?}"),
        })?;
        let proposal = Proposal::single_step(
            request,
            BTreeMap::from([(0, pool)]),
            transparent.iter().map(proposal_input).collect(),
            NonEmpty::from_vec(notes).map(ShieldedInputs::from_parts),
            // An Ironwood bundle needs an anchor also when it only has the
            // payment's output.
            eligible.anchor,
            balance,
            StandardFeeRule::Zip317,
            eligible.target,
            policy,
            false,
            self.params.is_nu_active(NetworkUpgrade::Nu6_3, target),
        )
        .map_err(|e| WalletError::Send {
            message: format!("the proposal: {e}"),
        })?;
        Ok(Built {
            proposal,
            amount,
            left_behind: LeftBehind {
                transparent_count,
                transparent_value: transparent_value.into_u64(),
                note_count,
                note_value: note_value.into_u64(),
            },
        })
    }
}

#[uniffi::export]
impl Wallet {
    /// Returns what [`send_max`](Wallet::send_max) would send to `address`:
    /// the amount, the fee, the paid address and pool, and the spendable
    /// funds one transaction could not take. It builds and validates the
    /// proposal without creating it: nothing is stored or locked. It checks
    /// neither a seed nor a fee limit nor an expected amount, which it does
    /// not take.
    pub fn estimate_send_max(
        &self,
        account_uuid: String,
        address: String,
        memo: Option<Vec<u8>>,
        min_confirmations: Option<u32>,
    ) -> Result<SendMaxEstimate, WalletError> {
        guard(|| {
            let uuid = parse_account(&account_uuid)?;
            let recipient = resolve_recipient(&self.params, &address)?;
            let memo = parse_memo(memo, &recipient)?;
            let db = self.db();
            if db.get_account(uuid)?.is_none() {
                return Err(WalletError::AccountNotFound);
            }
            let built = self.build_send_max(&db, uuid, &recipient, memo, min_confirmations)?;
            let fee = check_proposal(&self.params, &built.proposal, &recipient, None)?;
            Ok(SendMaxEstimate {
                amount: built.amount.into_u64(),
                fee,
                paid_address: recipient.address.encode(),
                paid_pool: recipient.pool,
                left_behind: built.left_behind,
            })
        })
    }

    /// Sends everything the account can spend in one transaction to
    /// `address`, and stores the transaction as unmined. Nothing is
    /// broadcast.
    ///
    /// The inputs are every input a [`send`](Wallet::send) could select: the
    /// account's Ironwood notes and its transparent outputs above 5,000
    /// zatoshis that are not coinbase outputs, under the confirmations
    /// policy of `min_confirmations`. One transaction spends at most 1,333
    /// transparent outputs and as many notes as [`MAX_IRONWOOD_ACTIONS`]
    /// allows, the largest of each. The rest is reported in the result as
    /// left behind. Those funds stay spendable by a later transaction,
    /// although on their own they may not cover its fee. The transaction has
    /// no change: the recipient gets the inputs less the fee.
    ///
    /// `expected_amount`, when set, is the amount the caller approved, such
    /// as the amount of an earlier [`estimate_send_max`](Wallet::estimate_send_max).
    /// The inputs can change in between, and if the amount differs the call
    /// fails with [`WalletError::AmountChanged`] and creates nothing.
    ///
    /// An input that becomes spendable after the estimate raises the fee and
    /// the amount together, and the fee limit is checked first, so
    /// [`WalletError::FeeTooHigh`] can mean the same thing. For either error
    /// the remedy is a new estimate.
    ///
    /// It fails with [`WalletError::InsufficientFunds`] when the inputs do
    /// not cover the fee and a payment of at least one zatoshi, or for a
    /// transparent recipient the smallest output nodes relay. The other
    /// arguments, the checks and the errors are those of `send`, and the
    /// seed is handled as there: only the copy this call works with is
    /// erased.
    #[allow(clippy::too_many_arguments)]
    pub fn send_max(
        &self,
        account_uuid: String,
        seed: Vec<u8>,
        address: String,
        memo: Option<Vec<u8>>,
        max_fee: u64,
        expected_amount: Option<u64>,
        min_confirmations: Option<u32>,
    ) -> Result<SendMaxResult, WalletError> {
        guard(|| {
            let seed = secret_seed(seed)?;
            let uuid = parse_account(&account_uuid)?;
            let recipient = resolve_recipient(&self.params, &address)?;
            let memo = parse_memo(memo, &recipient)?;
            let mut db = self.db();
            let usk = self.spending_key(&db, uuid, &seed)?;
            drop(seed);
            let built = self.build_send_max(&db, uuid, &recipient, memo, min_confirmations)?;
            let fee = check_proposal(&self.params, &built.proposal, &recipient, Some(max_fee))?;
            if let Some(expected) = expected_amount
                && expected != built.amount.into_u64()
            {
                return Err(WalletError::AmountChanged {
                    expected,
                    actual: built.amount.into_u64(),
                });
            }
            let txids = super::send::create(&mut db, &self.params, usk, &built.proposal)?;
            Ok(SendMaxResult {
                result: self.created(&db, txids.into(), fee, &recipient),
                amount: built.amount.into_u64(),
                left_behind: built.left_behind,
            })
        })
    }
}

#[cfg(test)]
mod tests {
    use std::sync::Arc;

    use tempfile::TempDir;
    use transparent::address::TransparentAddress;
    use zcash_keys::address::{Address, UnifiedAddress};
    use zcash_primitives::transaction::Transaction;
    use zcash_protocol::consensus::BranchId;

    use std::convert::Infallible;

    use super::*;
    use crate::{
        Account,
        testutil::{empty_block, encoded_blocks, regtest, tree_state},
        types::Utxo,
    };

    // The Sapling address of account 0 of the alpha funder.
    const ALPHA_SAPLING: &str = "zregtestsapling1uwt3xqagtnemsucergl4f5lcjj0qsh4hu2avqs6gp3fq62yke38dcyxg5ddewwx5pnjrkfmrr6w";

    const SEED: [u8; 32] = [8; 32];
    const OTHER_SEED: [u8; 32] = [9; 32];
    const TIP: u32 = 120;
    // Account 0 of the alpha funder of the simnet harness and its transparent
    // receiver: recipients outside the test wallet.
    const ALPHA_UA: &str = "uregtest13pvma5dl78lka0cl83u4jmm78emspd6rm9e56xgm3ttk4pxcwcr4guhdc5u8mg7z3fyr9zjec593khe5m4c3a825yx22lcjwm4anp2xvu4ej5frpc5dm25294c8w3x0pnnxjde38tz4fpgaglrrhx0k7z5259slahnxng23mhn8lhhff8dkeznyhynrfwlu3e8mzedknqathcdlv7hd";
    const ALPHA_TRANSPARENT: &str = "tmQbvCAJZfBjBztopcwVDbujsC33vFH1whm";

    /// A wallet with one account, scanned to [`TIP`] over empty blocks, that
    /// holds transparent outputs of the given values at its first receive
    /// address, mined at height 110.
    struct Funded {
        _dir: TempDir,
        w: Arc<Wallet>,
        account: Account,
        script: Vec<u8>,
    }

    fn funded(values: &[u64]) -> Funded {
        funded_from(100, values)
    }

    /// [`funded`] with the account's birthday at `birthday`.
    fn funded_from(birthday: u32, values: &[u64]) -> Funded {
        funded_with(birthday, 0, Scan::All, values)
    }

    /// How a fixture scans the blocks from the birthday to [`TIP`].
    #[derive(Clone, Copy, Debug)]
    enum Scan {
        /// In one batch.
        All,
        /// The more recent half, then the older half.
        RecentFirst,
        /// The more recent half only: the older half stays unscanned.
        RecentOnly,
    }

    /// The hex of a Sapling note commitment tree of `leaves` commitments, in
    /// the encoding of a lightwalletd tree state, and nothing for none.
    fn sapling_frontier(leaves: u32) -> String {
        if leaves == 0 {
            return String::new();
        }
        let mut tree = sapling::CommitmentTree::empty();
        for i in 0..leaves {
            let mut bytes = [0u8; 32];
            bytes[..4].copy_from_slice(&(i + 1).to_le_bytes());
            tree.append(sapling::Node::from_bytes(bytes).unwrap())
                .unwrap();
        }
        let mut out = vec![];
        zcash_primitives::merkle_tree::write_commitment_tree(&tree, &mut out).unwrap();
        hex::encode(out)
    }

    /// The Sapling commitment the block that mines the Ironwood note holds
    /// when a fixture asks for a new one.
    fn new_sapling_leaf() -> sapling::Node {
        let mut bytes = [0u8; 32];
        bytes[0] = 0x77;
        sapling::Node::from_bytes(bytes).unwrap()
    }

    /// The tree state at `height` of a chain whose Sapling tree holds
    /// `sapling` commitments, made before any block the tests scan.
    fn state_with(height: u32, sapling: u32) -> Vec<u8> {
        use prost::Message;
        let mut state =
            zcash_client_backend::proto::service::TreeState::decode(&tree_state(height, 0)[..])
                .unwrap();
        state.sapling_tree = sapling_frontier(sapling);
        state.encode_to_vec()
    }

    /// The blocks of `range`, with no transactions, on a chain whose Sapling
    /// and Ironwood trees hold the given numbers of commitments.
    fn blocks_with(range: std::ops::Range<u32>, sapling: u32, ironwood: u32) -> Vec<Vec<u8>> {
        use prost::Message;
        range
            .map(|h| {
                let mut b = empty_block(h, 0);
                b.chain_metadata = Some(
                    zcash_client_backend::proto::compact_formats::ChainMetadata {
                        sapling_commitment_tree_size: sapling,
                        ironwood_commitment_tree_size: ironwood,
                        ..Default::default()
                    },
                );
                b.encode_to_vec()
            })
            .collect()
    }

    /// [`funded_from`] on a chain whose Sapling tree already holds `sapling`
    /// commitments when the account begins, scanned as `scan` says.
    fn funded_with(birthday: u32, sapling: u32, scan: Scan, values: &[u64]) -> Funded {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("wallet.sqlite");
        let w = Wallet::open(path.to_str().unwrap().to_owned(), regtest(), None).unwrap();
        let account = w
            .create_account(
                "test".into(),
                SEED.to_vec(),
                state_with(birthday - 1, sapling),
                None,
                None,
            )
            .unwrap();
        w.update_chain_tip(TIP).unwrap();
        let mid = (birthday + TIP) / 2;
        match scan {
            Scan::All => {
                w.scan_blocks(
                    state_with(birthday - 1, sapling),
                    blocks_with(birthday..TIP + 1, sapling, 0),
                )
                .unwrap();
            }
            Scan::RecentFirst | Scan::RecentOnly => {
                w.scan_blocks(
                    state_with(mid - 1, sapling),
                    blocks_with(mid..TIP + 1, sapling, 0),
                )
                .unwrap();
                if matches!(scan, Scan::RecentFirst) {
                    w.scan_blocks(
                        state_with(birthday - 1, sapling),
                        blocks_with(birthday..mid, sapling, 0),
                    )
                    .unwrap();
                }
            }
        }
        let address = w
            .transparent_receivers(account.uuid.clone())
            .unwrap()
            .into_iter()
            .find(|a| !a.change && a.index == 0)
            .unwrap()
            .address;
        let params = regtest().params().unwrap();
        let Some(Address::Transparent(TransparentAddress::PublicKeyHash(hash))) =
            Address::decode(&params, &address)
        else {
            panic!("not a P2PKH address");
        };
        let mut script = vec![0x76, 0xa9, 0x14];
        script.extend_from_slice(&hash);
        script.extend_from_slice(&[0x88, 0xac]);
        for (i, value) in values.iter().enumerate() {
            let mut txid = [0u8; 32];
            txid[..8].copy_from_slice(&(i as u64 + 1).to_le_bytes());
            w.put_utxo(Utxo {
                txid: txid.to_vec(),
                index: 0,
                script: script.clone(),
                value_zat: *value,
                height: 110,
            })
            .unwrap();
        }
        Funded {
            _dir: dir,
            w,
            account,
            script,
        }
    }

    impl Funded {
        fn uuid(&self) -> String {
            self.account.uuid.clone()
        }

        fn spendable_value(&self) -> crate::wallet::send::SpendableValue {
            self.w.spendable(self.uuid(), None).unwrap()
        }

        fn spendable(&self) -> u64 {
            let v = self.w.spendable(self.uuid(), None).unwrap();
            assert_eq!(v.ironwood, 0);
            v.transparent
        }

        fn summary_transparent(&self) -> crate::types::PoolBalance {
            self.w
                .wallet_summary(None)
                .unwrap()
                .unwrap()
                .account_balances[0]
                .transparent
        }

        /// Asserts that nothing was created: no transaction to broadcast and
        /// every output still spendable.
        fn assert_untouched(&self, spendable: u64) {
            assert!(self.w.rebroadcast_inventory().unwrap().is_empty());
            assert_eq!(self.spendable(), spendable);
        }
    }

    fn decode(raw: &[u8]) -> Transaction {
        let params = regtest().params().unwrap();
        Transaction::read(
            raw,
            BranchId::for_height(&params, BlockHeight::from_u32(TIP + 1)),
        )
        .unwrap()
    }

    /// The notes a send max takes fit the action limit with the Sapling
    /// outputs of a payment to a Sapling receiver reserved; the rest are left
    /// behind. An Ironwood bundle of n spends and no output has max(n, 2)
    /// actions.
    #[test]
    fn the_sapling_outputs_are_reserved_from_the_note_budget() {
        let padded = |n: usize| Ok(if n == 0 { 0 } else { n.max(2) });
        let sapling = crate::wallet::send::sapling_outputs(1).unwrap();
        assert_eq!(sapling, 2);
        let budget = MAX_IRONWOOD_ACTIONS - sapling;
        assert_eq!(
            spends_within(200, MAX_IRONWOOD_ACTIONS, padded).unwrap(),
            165
        );
        assert_eq!(spends_within(200, budget, padded).unwrap(), 163);
        assert_eq!(spends_within(163, budget, padded).unwrap(), 163);
        assert_eq!(spends_within(1, budget, padded).unwrap(), 1);
        assert_eq!(spends_within(0, budget, padded).unwrap(), 0);
        // With the payment's Ironwood output counted, one action less is left
        // for spends.
        let paying = |n: usize| Ok((n.max(1)).max(2));
        assert_eq!(
            spends_within(200, MAX_IRONWOOD_ACTIONS, paying).unwrap(),
            165
        );
        // The limit holds for what is taken.
        let taken = spends_within(200, budget, padded).unwrap();
        crate::wallet::send::check_shielded_limit(padded(taken).unwrap(), sapling).unwrap();
        assert!(
            crate::wallet::send::check_shielded_limit(padded(taken + 1).unwrap(), sapling).is_err()
        );
    }

    #[test]
    fn keep_largest_splits_off_the_smallest() {
        let z = |v| Zatoshis::from_u64(v).unwrap();
        let (kept, n, value) =
            keep_largest(vec![(1, 5), (2, 9), (3, 5), (4, 7)], |x| z(x.1), 2).unwrap();
        assert_eq!(kept, vec![(2, 9), (4, 7)]);
        assert_eq!((n, value), (2, z(10)));
        let (kept, n, value) = keep_largest(vec![(1, 5)], |x| z(x.1), 3).unwrap();
        assert_eq!((kept.len(), n, value), (1, 0, Zatoshis::ZERO));
        let (kept, n, _) = keep_largest(vec![(1, 5), (2, 5)], |x| z(x.1), 1).unwrap();
        // Equal values keep their order.
        assert_eq!((kept, n), (vec![(1, 5)], 1));
    }

    #[test]
    fn an_output_of_5000_is_not_eligible() {
        let f = funded(&[5_000, 5_001]);
        assert_eq!(f.spendable(), 5_001);
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap_err();
        // 5,001 does not cover the fee of 10,000.
        assert!(
            matches!(
                est,
                WalletError::InsufficientFunds {
                    available: 5_001,
                    required: 10_054
                }
            ),
            "{est:?}"
        );
        // The summary judges the outputs of an address together: the two sum
        // to 10,001, above the marginal fee, and count as spendable.
        let s = f.summary_transparent();
        assert_eq!((s.spendable, s.uneconomic), (10_001, 0), "{s:?}");
    }

    #[test]
    fn the_100000_and_4000_pair() {
        let f = funded(&[100_000, 4_000]);
        // The summary counts the 4,000 as spendable, selection does not.
        let s = f.summary_transparent();
        assert_eq!(s.spendable, 104_000, "{s:?}");
        assert_eq!(f.spendable(), 100_000);
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_UA.into(), None, None)
                .unwrap();
        assert_eq!(
            est,
            SendMaxEstimate {
                amount: 85_000,
                fee: 15_000,
                paid_address: ALPHA_UA.into(),
                paid_pool: PaidPool::Ironwood,
                left_behind: LeftBehind::default(),
            }
        );
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap();
        assert_eq!((est.amount, est.fee), (90_000, 10_000));
    }

    #[test]
    fn the_transparent_cap_leaves_the_smallest_outputs() {
        let values: Vec<u64> = (0..TRANSPARENT_INPUT_CAP as u64 + 2)
            .map(|i| 10_000 + i)
            .collect();
        let f = funded(&values);
        let total: u64 = values.iter().sum();
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap();
        assert_eq!(
            est.left_behind,
            LeftBehind {
                transparent_count: 2,
                transparent_value: 10_000 + 10_001,
                note_count: 0,
                note_value: 0,
            }
        );
        // One logical action per input: 1,333 inputs against one output.
        assert_eq!(est.fee, 5_000 * TRANSPARENT_INPUT_CAP as u64);
        assert_eq!(est.amount, total - 20_001 - est.fee);
    }

    #[test]
    fn send_max_from_transparent_outputs_to_a_transparent_address() {
        let f = funded(&[100_000, 70_000]);
        let res =
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                None,
                10_000,
                Some(160_000),
                None,
            )
            .unwrap();
        assert_eq!((res.amount, res.result.fee), (160_000, 10_000));
        assert_eq!(res.left_behind, LeftBehind::default());
        assert_eq!(res.result.paid_address, ALPHA_TRANSPARENT);
        let tx = decode(res.result.transactions[0].raw.as_ref().unwrap());
        let bundle = tx.transparent_bundle().unwrap();
        assert_eq!((bundle.vin.len(), bundle.vout.len()), (2, 1));
        assert_eq!(bundle.vout[0].value().into_u64(), 160_000);
        assert!(tx.sapling_bundle().is_none() && tx.orchard_bundle().is_none());
        assert!(tx.ironwood_bundle().is_none());
        assert_eq!(f.w.rebroadcast_inventory().unwrap().len(), 1);
        assert_eq!(f.spendable(), 0);
    }

    #[test]
    fn a_send_that_spends_its_inputs_exactly() {
        let f = funded(&[100_000]);
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                90_000,
                None,
                10_000,
                None,
            )
            .unwrap();
        assert_eq!(res.fee, 10_000);
        let tx = decode(res.transactions[0].raw.as_ref().unwrap());
        let bundle = tx.transparent_bundle().unwrap();
        // No change: the inputs are the payment and the fee.
        assert_eq!((bundle.vin.len(), bundle.vout.len()), (1, 1));
        assert!(tx.ironwood_bundle().is_none());
        assert_eq!(f.w.rebroadcast_inventory().unwrap().len(), 1);
        assert_eq!(f.spendable(), 0);
    }

    /// The amount the caller approved is the amount paid, or nothing is
    /// created.
    #[test]
    fn send_max_checks_the_expected_amount() {
        let f = funded(&[100_000]);
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap();
        assert_eq!(est.amount, 90_000);
        // An output arrives between the estimate and the send.
        f.w.put_utxo(Utxo {
            txid: vec![0xee; 32],
            index: 0,
            script: f.script.clone(),
            value_zat: 20_000,
            height: 110,
        })
        .unwrap();
        let send = |expected| {
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                None,
                10_000,
                expected,
                None,
            )
        };
        assert!(matches!(
            send(Some(est.amount)),
            Err(WalletError::AmountChanged {
                expected: 90_000,
                actual: 110_000
            })
        ));
        f.assert_untouched(120_000);
        assert_eq!(send(Some(110_000)).unwrap().amount, 110_000);
    }

    #[test]
    fn the_transparent_floor() {
        let f = funded(&[100_000]);
        let estimate = |amount| {
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), amount, None, None)
        };
        assert!(matches!(
            estimate(53),
            Err(WalletError::AmountBelowMinimum { minimum: 54 })
        ));
        // 54 pays, with Ironwood change.
        assert_eq!(estimate(54).unwrap().fee, 15_000);
        assert!(matches!(
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                53,
                None,
                20_000,
                None
            ),
            Err(WalletError::AmountBelowMinimum { minimum: 54 })
        ));
        f.assert_untouched(100_000);

        // Send max to a transparent address needs the fee and 54.
        let f = funded(&[10_053]);
        let err =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap_err();
        assert!(
            matches!(
                err,
                WalletError::InsufficientFunds {
                    available: 10_053,
                    required: 10_054
                }
            ),
            "{err:?}"
        );
        let f = funded(&[10_054]);
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap();
        assert_eq!((est.amount, est.fee), (54, 10_000));
    }

    #[test]
    fn checks_that_fail_store_nothing() {
        let f = funded(&[100_000]);
        let params = regtest().params().unwrap();
        let Some(Address::Unified(alpha)) = Address::decode(&params, ALPHA_UA) else {
            panic!("ALPHA_UA is not a unified address");
        };
        let t: TransparentAddress = *alpha.transparent().unwrap();
        // The address of the transparent receiver alone, with an expiry time
        // in the past.
        let full =
            UnifiedAddress::from_receivers(alpha.orchard().copied(), None, Some(t), None, Some(1))
                .unwrap();
        let expired = crate::recipient::transparent_fallback(&params, &full, &t)
            .unwrap()
            .encode();

        let send = |address: &str, amount, max_fee| {
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                address.into(),
                amount,
                None,
                max_fee,
                None,
            )
            .unwrap_err()
        };
        assert!(matches!(
            send(ALPHA_TRANSPARENT, 90_000, 9_999),
            WalletError::FeeTooHigh {
                fee: 10_000,
                max_fee: 9_999
            }
        ));
        assert!(matches!(
            send(&expired, 50_000, 20_000),
            WalletError::AddressExpired { .. }
        ));
        assert!(matches!(
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                None,
                9_999,
                None,
                None
            ),
            Err(WalletError::FeeTooHigh {
                fee: 10_000,
                max_fee: 9_999
            })
        ));
        assert!(matches!(
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                expired.clone(),
                None,
                20_000,
                None,
                None
            ),
            Err(WalletError::AddressExpired { .. })
        ));
        assert!(matches!(
            f.w.estimate_send_max(f.uuid(), expired, None, None),
            Err(WalletError::AddressExpired { .. })
        ));
        f.assert_untouched(100_000);
    }

    #[test]
    fn send_max_arguments_are_checked() {
        let f = funded(&[100_000]);
        let send_max = |uuid: String, seed: &[u8], address: &str, memo: Option<Vec<u8>>| {
            f.w.send_max(
                uuid,
                seed.to_vec(),
                address.into(),
                memo,
                20_000,
                None,
                None,
            )
            .unwrap_err()
        };
        assert!(matches!(
            send_max(f.uuid(), &OTHER_SEED, ALPHA_UA, None),
            WalletError::SeedMismatch
        ));
        assert!(matches!(
            send_max(f.uuid(), &SEED, ALPHA_TRANSPARENT, Some(vec![])),
            WalletError::MemoNotAllowed
        ));
        // A TEX address cannot be paid.
        let params = regtest().params().unwrap();
        let Some(Address::Transparent(TransparentAddress::PublicKeyHash(hash))) =
            Address::decode(&params, ALPHA_TRANSPARENT)
        else {
            panic!("not a P2PKH address");
        };
        let tex = Address::Tex(hash).encode(&params);
        assert!(matches!(
            send_max(f.uuid(), &SEED, &tex, None),
            WalletError::UnsupportedRecipient { .. }
        ));
        assert!(matches!(
            send_max(uuid::Uuid::new_v4().to_string(), &SEED, ALPHA_UA, None),
            WalletError::AccountNotFound
        ));
        assert!(matches!(
            f.w.estimate_send_max(
                uuid::Uuid::new_v4().to_string(),
                ALPHA_UA.into(),
                None,
                None
            ),
            Err(WalletError::AccountNotFound)
        ));
        f.assert_untouched(100_000);

        // Before the wallet knows the chain.
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("wallet.sqlite");
        let w = Wallet::open(path.to_str().unwrap().to_owned(), regtest(), None).unwrap();
        let account = w
            .create_account("test".into(), SEED.to_vec(), tree_state(99, 0), None, None)
            .unwrap();
        assert!(matches!(
            w.estimate_send_max(account.uuid, ALPHA_UA.into(), None, None),
            Err(WalletError::NotSynced { .. })
        ));
    }

    /// Compares send max with librustzcash's `propose_send_max_transfer`
    /// for accounts without transparent funds, on wallet databases that a
    /// harness run left behind (the Go test TestHarnessSendMaxOracleWallets
    /// writes them). Run with:
    ///
    ///   ZECLIB_ORACLE_DBS=<path>:<path> cargo test --release -- --ignored oracle
    #[test]
    #[ignore]
    fn oracle_parity_without_transparent_funds() {
        let paths = std::env::var("ZECLIB_ORACLE_DBS").expect("ZECLIB_ORACLE_DBS is not set");
        for path in paths.split(':') {
            let w = Wallet::open(path.into(), regtest(), None).unwrap();
            let account = w.accounts().unwrap().remove(0);
            let est = w
                .estimate_send_max(account.uuid.clone(), ALPHA_UA.into(), None, None)
                .unwrap();
            let uuid = parse_account(&account.uuid).unwrap();
            let mut db = w.db();
            let oracle = zcash_client_backend::data_api::wallet::propose_send_max_transfer::<
                _,
                _,
                _,
                Infallible,
            >(
                &mut *db,
                &w.params,
                uuid,
                &[zcash_protocol::ShieldedPool::Ironwood],
                &StandardFeeRule::Zip317,
                zcash_address::ZcashAddress::try_from_encoded(ALPHA_UA).unwrap(),
                None,
                zcash_client_backend::data_api::MaxSpendMode::MaxSpendable,
                confirmations_policy(None).unwrap(),
                &zcash_client_backend::data_api::locking::LockedInputPolicy::Exclude,
                None,
            )
            .unwrap();
            let step = oracle.steps().first();
            let fee = step.balance().fee_required().into_u64();
            let amount = step
                .transaction_request()
                .payments()
                .values()
                .next()
                .and_then(|p| p.amount())
                .unwrap()
                .into_u64();
            let notes = step.shielded_inputs().map_or(0, |s| s.notes().len());
            eprintln!(
                "{path}: {notes} notes, oracle amount {amount} fee {fee}, send max amount {} fee {}",
                est.amount, est.fee
            );
            assert_eq!((est.amount, est.fee), (amount, fee), "{path}");
            assert_eq!(est.left_behind, LeftBehind::default(), "{path}");
        }
    }

    fn is_not_synced<T: std::fmt::Debug>(r: Result<T, WalletError>) -> bool {
        matches!(r, Err(WalletError::NotSynced { .. }))
    }

    /// The expiry height of the created transaction `raw`.
    fn expiry_of(raw: &[u8]) -> u32 {
        u32::from(decode(raw).expiry_height())
    }

    /// A created transaction the scan cannot see (transparent inputs to a
    /// transparent recipient, no change) holds its inputs past its expiry at
    /// the tip until its status request is settled: the blocks through its
    /// expiry are scanned, and the server reports it unmined at the tip.
    #[test]
    fn an_unseen_created_transaction_holds_its_inputs_until_settled() {
        let f = funded(&[100_000]);
        let res =
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                None,
                1_000_000,
                None,
                None,
            )
            .unwrap();
        let created = &res.result.transactions[0];
        let expiry = expiry_of(created.raw.as_ref().unwrap());
        assert!(
            f.w.transaction_data_requests().unwrap().iter().any(
                |r| matches!(r, crate::types::TransactionDataRequest::GetStatus { txid } if *txid == created.txid)
            ),
            "the transaction has no status request"
        );
        let estimates = |f: &Funded| {
            (
                f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None),
                f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None),
            )
        };

        // Before its expiry the inputs are held as spent: no funds.
        f.w.update_chain_tip(expiry - 1).unwrap();
        let (max, transfer) = estimates(&f);
        assert!(
            matches!(max, Err(WalletError::InsufficientFunds { .. })),
            "{max:?}"
        );
        assert!(
            matches!(transfer, Err(WalletError::InsufficientFunds { .. })),
            "{transfer:?}"
        );

        // At a tip at its expiry the library releases the inputs, and the
        // wallet refuses to spend them while the fate is open.
        f.w.update_chain_tip(expiry).unwrap();
        let (max, transfer) = estimates(&f);
        assert!(is_not_synced(max) && is_not_synced(transfer));
        assert!(is_not_synced(f.w.send_max(
            f.uuid(),
            SEED.to_vec(),
            ALPHA_TRANSPARENT.into(),
            None,
            1_000_000,
            None,
            None,
        )));
        assert!(is_not_synced(f.w.send(
            f.uuid(),
            SEED.to_vec(),
            ALPHA_TRANSPARENT.into(),
            20_000,
            None,
            1_000_000,
            None,
        )));

        // The blocks through the expiry are scanned; the status request is
        // still open.
        f.w.scan_blocks(tree_state(TIP, 0), encoded_blocks(TIP + 1..expiry + 1, 0))
            .unwrap();
        let (max, transfer) = estimates(&f);
        assert!(is_not_synced(max) && is_not_synced(transfer));

        // The server reports it unmined at the tip: it expired, and its
        // inputs can be spent again.
        f.w.set_transaction_status(
            created.txid.clone(),
            crate::types::TransactionStatus::TxidNotRecognized,
        )
        .unwrap();
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
                .unwrap();
        assert_eq!(est.amount + est.fee, 100_000);
        f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
            .unwrap();
    }

    /// A created transaction the scan can see (it has Ironwood change) holds
    /// its inputs past its expiry at the tip until the blocks through its
    /// expiry are scanned.
    #[test]
    fn a_seen_created_transaction_holds_its_inputs_until_scanned() {
        let f = funded(&[100_000]);
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                20_000,
                None,
                1_000_000,
                None,
            )
            .unwrap();
        let created = &res.transactions[0];
        let expiry = expiry_of(created.raw.as_ref().unwrap());
        assert!(
            !f.w.transaction_data_requests().unwrap().iter().any(
                |r| matches!(r, crate::types::TransactionDataRequest::GetStatus { txid } if *txid == created.txid)
            ),
            "a transaction the scan can see has a status request"
        );
        let transfer = |f: &Funded| {
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
        };
        f.w.update_chain_tip(expiry).unwrap();
        assert!(is_not_synced(transfer(&f)));
        f.w.scan_blocks(tree_state(TIP, 0), encoded_blocks(TIP + 1..expiry, 0))
            .unwrap();
        assert!(is_not_synced(transfer(&f)));
        f.w.scan_blocks(
            tree_state(expiry - 1, 0),
            encoded_blocks(expiry..expiry + 1, 0),
        )
        .unwrap();
        transfer(&f).unwrap();
    }

    /// Without a created transaction past its expiry, a tip ahead of the
    /// scanned height refuses nothing.
    #[test]
    fn a_tip_ahead_of_the_scan_alone_refuses_nothing() {
        let f = funded(&[100_000]);
        f.w.update_chain_tip(TIP + 50).unwrap();
        f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
            .unwrap();
        f.w.estimate_send_max(f.uuid(), ALPHA_TRANSPARENT.into(), None, None)
            .unwrap();
    }

    /// Change below the marginal fee fails as dust change, not as
    /// insufficient funds, for a send and its estimate, and creates nothing.
    /// Funds that do not cover the payment still fail as insufficient.
    #[test]
    fn dust_change_has_an_error_of_its_own() {
        let f = funded(&[100_000]);
        let fee =
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
                .unwrap()
                .fee;
        let amount = 100_000 - fee - 1_000;
        let est =
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), amount, None, None)
                .unwrap_err();
        assert!(
            matches!(
                est,
                WalletError::DustChange {
                    change: 1_000,
                    threshold: 5_000
                }
            ),
            "{est:?}"
        );
        let sent =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                amount,
                None,
                1_000_000,
                None,
            )
            .unwrap_err();
        assert!(matches!(sent, WalletError::DustChange { .. }), "{sent:?}");
        f.assert_untouched(100_000);

        // No change at all is not dust.
        f.w.estimate_transfer(
            f.uuid(),
            ALPHA_TRANSPARENT.into(),
            100_000 - fee,
            None,
            None,
        )
        .unwrap();
        // Change of the threshold is not dust.
        f.w.estimate_transfer(
            f.uuid(),
            ALPHA_TRANSPARENT.into(),
            100_000 - fee - 5_000,
            None,
            None,
        )
        .unwrap();
        let short =
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 100_000, None, None)
                .unwrap_err();
        assert!(
            matches!(short, WalletError::InsufficientFunds { .. }),
            "{short:?}"
        );
    }

    /// A created transaction the scan cannot see, settled as unmined at a tip
    /// at its expiry, is rewound below its expiry: its status request is
    /// armed again, and sends are refused once the tip passes the expiry
    /// again until a fresh report settles it, unmined in one run and mined in
    /// the other.
    #[test]
    fn a_rewind_below_the_expiry_reopens_a_settled_transaction() {
        for mined in [false, true] {
            let f = funded(&[100_000]);
            let res =
                f.w.send_max(
                    f.uuid(),
                    SEED.to_vec(),
                    ALPHA_TRANSPARENT.into(),
                    None,
                    1_000_000,
                    None,
                    None,
                )
                .unwrap();
            let created = &res.result.transactions[0];
            let txid = created.txid.clone();
            let expiry = expiry_of(created.raw.as_ref().unwrap());
            let has_request = |f: &Funded| {
                f.w.transaction_data_requests().unwrap().iter().any(
                    |r| matches!(r, crate::types::TransactionDataRequest::GetStatus { txid: t } if *t == txid),
                )
            };
            let transfer = |f: &Funded| {
                f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
            };

            // Settled unmined at a tip at its expiry: the request is closed
            // and the input is free.
            f.w.update_chain_tip(expiry).unwrap();
            f.w.scan_blocks(tree_state(TIP, 0), encoded_blocks(TIP + 1..expiry + 1, 0))
                .unwrap();
            f.w.set_transaction_status(
                txid.clone(),
                crate::types::TransactionStatus::TxidNotRecognized,
            )
            .unwrap();
            assert!(!has_request(&f));
            transfer(&f).unwrap();

            // A rewind below the expiry: the request is armed again, and the
            // transaction can be mined, so its input is held.
            let rewound = f.w.rewind_to_height(expiry - 5).unwrap();
            assert!(rewound > TIP && rewound < expiry, "rewound to {rewound}");
            assert!(has_request(&f), "the status request was not armed again");
            assert!(
                matches!(transfer(&f), Err(WalletError::InsufficientFunds { .. })),
                "{:?}",
                transfer(&f)
            );

            // The tip passes the expiry again, and the blocks through it are
            // scanned; with the fresh report missing, sends are refused.
            f.w.update_chain_tip(expiry).unwrap();
            assert!(is_not_synced(transfer(&f)));
            f.w.scan_blocks(
                tree_state(rewound, 0),
                encoded_blocks(rewound + 1..expiry + 1, 0),
            )
            .unwrap();
            assert!(is_not_synced(transfer(&f)));

            if mined {
                // Mined on the new branch: its input stays spent.
                f.w.set_transaction_status(
                    txid.clone(),
                    crate::types::TransactionStatus::Mined { height: expiry - 1 },
                )
                .unwrap();
                assert!(
                    matches!(transfer(&f), Err(WalletError::InsufficientFunds { .. })),
                    "{:?}",
                    transfer(&f)
                );
            } else {
                f.w.set_transaction_status(
                    txid.clone(),
                    crate::types::TransactionStatus::TxidNotRecognized,
                )
                .unwrap();
                assert!(!has_request(&f));
                transfer(&f).unwrap();
            }
        }
    }

    /// The earliest rewind of an account born at height 1, the first block
    /// that can hold Ironwood funds on regtest, still leaves a chain tip, so
    /// the observation is reopened. zcash_client_sqlite truncates only to a
    /// scanned block that every pool's tree can truncate to
    /// (`select_truncation_height`, wallet.rs:4208-4240): here the first
    /// checkpoint of the anchor grid, 36, and never below the birthday. The
    /// scan range holding that block is kept, with its end at the block plus
    /// one (`trim_scan_queue_to`, wallet.rs:5062-5079), so the chain tip is
    /// the truncation height and the scan queue is never emptied. Below the
    /// first grid checkpoint the rewind is refused; the library names 0, the
    /// checkpoint account creation made, as safe, although no scanned block
    /// is there and a rewind to it is refused too.
    #[test]
    fn the_earliest_rewind_keeps_a_chain_tip() {
        let f = funded_from(1, &[100_000]);
        let res =
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                None,
                1_000_000,
                None,
                None,
            )
            .unwrap();
        let created = &res.result.transactions[0];
        let txid = created.txid.clone();
        let expiry = expiry_of(created.raw.as_ref().unwrap());
        f.w.update_chain_tip(expiry).unwrap();
        f.w.scan_blocks(tree_state(TIP, 0), encoded_blocks(TIP + 1..expiry + 1, 0))
            .unwrap();
        f.w.set_transaction_status(
            txid.clone(),
            crate::types::TransactionStatus::TxidNotRecognized,
        )
        .unwrap();
        let has_request = |f: &Funded| {
            f.w.transaction_data_requests().unwrap().iter().any(
                |r| matches!(r, crate::types::TransactionDataRequest::GetStatus { txid: t } if *t == txid),
            )
        };
        assert!(!has_request(&f));

        for below in [0, 1, 35] {
            assert!(
                matches!(
                    f.w.rewind_to_height(below),
                    Err(WalletError::RewindInvalid { .. })
                ),
                "a rewind to {below}"
            );
        }
        assert!(!has_request(&f), "a refused rewind changed the observation");
        let rewound = f.w.rewind_to_height(50).unwrap();
        assert_eq!(rewound, 36);
        assert_eq!(f.w.chain_tip_height().unwrap(), Some(rewound));
        assert!(has_request(&f), "the status request was not armed again");

        // Past the expiry again, sends wait for a fresh report.
        f.w.update_chain_tip(expiry).unwrap();
        f.w.scan_blocks(
            tree_state(rewound, 0),
            encoded_blocks(rewound + 1..expiry + 1, 0),
        )
        .unwrap();
        let transfer = |f: &Funded| {
            f.w.estimate_transfer(f.uuid(), ALPHA_TRANSPARENT.into(), 20_000, None, None)
        };
        assert!(is_not_synced(transfer(&f)));
        f.w.set_transaction_status(txid, crate::types::TransactionStatus::TxidNotRecognized)
            .unwrap();
        // The rewind unmined the funding output at 110; the next query for
        // unspent outputs records it again, as here.
        let mut funding = [0u8; 32];
        funding[0] = 1;
        f.w.put_utxo(Utxo {
            txid: funding.to_vec(),
            index: 0,
            script: f.script.clone(),
            value_zat: 100_000,
            height: 110,
        })
        .unwrap();
        transfer(&f).unwrap();
    }

    /// A wallet that holds an Ironwood note: the change of a payment from
    /// its transparent output, mined at TIP + 1 in a block that carries the
    /// payment's Ironwood actions, and followed by ten empty blocks.
    fn ironwood_funded() -> Funded {
        ironwood_funded_with(0, Scan::All, false)
    }

    /// [`ironwood_funded`] on a chain whose Sapling tree holds `sapling`
    /// commitments from before the account began, scanned as
    /// [`funded_with`] scans. With `new_sapling`, the block that mines the
    /// note also holds a Sapling commitment of someone else's, so the
    /// Sapling root after it differs from the root before.
    fn ironwood_funded_with(sapling: u32, scan: Scan, new_sapling: bool) -> Funded {
        use prost::Message;
        use zcash_client_backend::proto::compact_formats::{
            ChainMetadata, CompactOrchardAction, CompactTx,
        };
        let f = funded_with(100, sapling, scan, &[300_000]);
        let after = sapling + u32::from(new_sapling);
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_TRANSPARENT.into(),
                20_000,
                None,
                1_000_000,
                None,
            )
            .unwrap();
        let tx = decode(res.transactions[0].raw.as_ref().unwrap());
        let actions: Vec<CompactOrchardAction> = tx
            .ironwood_bundle()
            .expect("the payment has Ironwood change")
            .actions()
            .iter()
            .map(CompactOrchardAction::from)
            .collect();
        let metadata = Some(ChainMetadata {
            sapling_commitment_tree_size: after,
            ironwood_commitment_tree_size: actions.len() as u32,
            ..Default::default()
        });
        let mut mined = empty_block(TIP + 1, 0);
        mined.vtx.push(CompactTx {
            txid: tx.txid().as_ref().to_vec(),
            ironwood_actions: actions,
            ..Default::default()
        });
        if new_sapling {
            mined.vtx.push(CompactTx {
                index: 1,
                txid: vec![0xaa; 32],
                outputs: vec![
                    zcash_client_backend::proto::compact_formats::CompactSaplingOutput {
                        cmu: new_sapling_leaf().to_bytes().to_vec(),
                        ephemeral_key: vec![0; 32],
                        ciphertext: vec![0; 52],
                    },
                ],
                ..Default::default()
            });
        }
        mined.chain_metadata = metadata;
        let mut blocks = vec![mined.encode_to_vec()];
        for h in TIP + 2..TIP + 12 {
            let mut b = empty_block(h, 0);
            b.chain_metadata = metadata;
            blocks.push(b.encode_to_vec());
        }
        f.w.update_chain_tip(TIP + 11).unwrap();
        f.w.scan_blocks(state_with(TIP, sapling), blocks).unwrap();
        f
    }

    /// The Sapling anchor of a payment comes from the Sapling tree the scan
    /// keeps from the frontier of the tree state it starts from, without
    /// Sapling subtree roots or Sapling notes of the wallet's. The account
    /// begins on a chain whose Sapling tree holds five commitments, and the
    /// block that mines its Ironwood note adds a sixth, so the Sapling root
    /// at the anchor depends on the anchor's height. Run with every block
    /// scanned, with the recent blocks scanned before the older ones, and
    /// with the older blocks left unscanned while the wallet is funded and
    /// pays. Each time the proposal's anchor height is read, the wallet's
    /// Sapling root at that height is the root of the tree at that height,
    /// and the payment is built and its Sapling bundle verifies.
    ///
    /// With the older blocks unscanned, the Ironwood note is not spendable:
    /// zcash_client_sqlite holds it back as pending spendability, as it holds
    /// back any note of a shard with unscanned ranges, whatever the
    /// recipient. The payment is then made from a transparent output, which
    /// needs the Sapling and the Ironwood anchors but no note, so that run
    /// shows the Sapling anchor is had with a hole in the history, not that
    /// such a note can be spent.
    #[test]
    fn the_sapling_anchor_comes_from_the_scanned_frontier() {
        let before: sapling::CommitmentTree = zcash_primitives::merkle_tree::read_commitment_tree(
            &hex::decode(sapling_frontier(5)).unwrap()[..],
        )
        .unwrap();
        let mut after = before.clone();
        after.append(new_sapling_leaf()).unwrap();
        assert_ne!(before.root(), after.root());
        for scan in [Scan::All, Scan::RecentFirst, Scan::RecentOnly] {
            let f = ironwood_funded_with(5, scan, true);
            let older_unscanned = matches!(scan, Scan::RecentOnly);
            let mut spent = vec![];
            if older_unscanned {
                assert!(
                    f.w.fully_scanned_height().unwrap().is_none_or(|h| h < 110),
                    "the older blocks were scanned"
                );
                assert_eq!(f.spendable_value().ironwood, 0, "the note is spendable");
                let mut txid = [0u8; 32];
                txid[0] = 0x0b;
                f.w.put_utxo(Utxo {
                    txid: txid.to_vec(),
                    index: 0,
                    script: f.script.clone(),
                    value_zat: 200_000,
                    height: 125,
                })
                .unwrap();
                spent.push(transparent::bundle::TxOut::new(
                    Zatoshis::from_u64(200_000).unwrap(),
                    funded_script(&f),
                ));
            }
            let uuid = parse_account(&f.uuid()).unwrap();
            let recipient = resolve_recipient(&regtest().params().unwrap(), ALPHA_SAPLING).unwrap();
            let amount = Zatoshis::from_u64(30_000).unwrap();
            let anchor = {
                let mut db = f.w.db();
                let proposal =
                    f.w.propose(
                        &mut db,
                        uuid,
                        recipient,
                        amount,
                        None,
                        confirmations_policy(None).unwrap(),
                    )
                    .unwrap();
                let anchor = proposal.steps().first().anchor_height().unwrap();
                let root =
                    zcash_client_backend::data_api::WalletCommitmentTrees::with_sapling_tree_mut(
                        &mut *db,
                        |tree| tree.root_at_checkpoint_id(&anchor),
                    )
                    .unwrap();
                let want = if u32::from(anchor) > TIP {
                    after.root()
                } else {
                    before.root()
                };
                assert_eq!(
                    root,
                    Some(want),
                    "{scan:?}: the root at the anchor {anchor}"
                );
                anchor
            };
            eprintln!("{scan:?}: the proposal's anchor is at height {anchor}");
            let res =
                f.w.send(
                    f.uuid(),
                    SEED.to_vec(),
                    ALPHA_SAPLING.into(),
                    30_000,
                    None,
                    1_000_000,
                    None,
                )
                .unwrap_or_else(|e| panic!("{scan:?}: the payment failed: {e:?}"));
            let raw = res.transactions[0].raw.as_ref().unwrap();
            let tx = decode(raw);
            assert_eq!(
                tx.transparent_bundle().is_some_and(|b| !b.vin.is_empty()),
                older_unscanned,
                "{scan:?}: the inputs"
            );
            verify_sapling_payment(&tx, 30_000, &shielded_sighash(decode(raw), spent));
        }
    }

    /// A payment to a Sapling receiver from Ironwood notes is proven with the
    /// Sapling output parameters: two Sapling outputs, no Sapling spend, a
    /// Sapling value balance of minus the amount, output proofs and a
    /// binding signature that verify, and change in the Ironwood pool.
    #[test]
    fn a_payment_to_a_sapling_receiver_is_proven() {
        let f = ironwood_funded();
        let notes = f.w.spendable(f.uuid(), None).unwrap().ironwood;
        assert!(notes > 0, "no Ironwood note to spend");

        let est =
            f.w.estimate_transfer(f.uuid(), ALPHA_SAPLING.into(), 50_000, None, None)
                .unwrap();
        assert_eq!(est.paid_pool, PaidPool::Sapling);
        let start = std::time::Instant::now();
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_SAPLING.into(),
                50_000,
                Some(b"to Sapling".to_vec()),
                est.fee,
                None,
            )
            .unwrap();
        eprintln!(
            "the payment to a Sapling receiver took {:?}, fee {}",
            start.elapsed(),
            res.fee
        );
        assert_eq!(
            (res.paid_pool, res.paid_address.as_str(), res.fee),
            (PaidPool::Sapling, ALPHA_SAPLING, est.fee)
        );
        // Two Sapling outputs and two Ironwood actions (one note spent, the
        // change).
        assert_eq!(res.fee, 5_000 * (2 + 2));

        let tx = decode(res.transactions[0].raw.as_ref().unwrap());
        assert!(
            tx.transparent_bundle().is_none_or(|b| b.vin.is_empty()),
            "a transparent input"
        );
        assert!(tx.ironwood_bundle().is_some(), "no Ironwood change");
        // Without transparent inputs the signature hash of the shielded
        // parts is the transaction ID's digest (ZIP 244). The general
        // computation gives the same.
        let sighash: [u8; 32] = *tx.txid().as_ref();
        assert_eq!(
            shielded_sighash(decode(res.transactions[0].raw.as_ref().unwrap()), vec![]),
            sighash
        );
        verify_sapling_payment(&tx, 50_000, &sighash);
    }

    /// A transparent authorization that carries what the inputs spend, their
    /// amounts and scripts, as the signature hash commits to them.
    #[derive(Debug)]
    struct Spent(Vec<transparent::bundle::TxOut>);

    impl transparent::bundle::Authorization for Spent {
        type ScriptSig = ();
    }

    impl transparent::sighash::TransparentAuthorizingContext for Spent {
        fn input_amounts(&self) -> Vec<Zatoshis> {
            self.0.iter().map(|o| o.value()).collect()
        }
        fn input_scriptpubkeys(&self) -> Vec<transparent::address::Script> {
            self.0.iter().map(|o| o.script_pubkey().clone()).collect()
        }
    }

    struct WithSpent(Vec<transparent::bundle::TxOut>);

    impl transparent::bundle::MapAuth<transparent::bundle::Authorized, Spent> for WithSpent {
        fn map_script_sig(&self, _: transparent::address::Script) {}
        fn map_authorization(&self, _: transparent::bundle::Authorized) -> Spent {
            Spent(self.0.clone())
        }
    }

    struct SighashAuth;

    impl zcash_primitives::transaction::Authorization for SighashAuth {
        type TransparentAuth = Spent;
        type SaplingAuth = sapling::bundle::Authorized;
        type OrchardAuth = orchard::bundle::Authorized;
    }

    /// The signature hash of the shielded parts of `tx`, whose transparent
    /// inputs spend `spent`, in order (ZIP 244 and its version 6 form).
    fn shielded_sighash(tx: Transaction, spent: Vec<transparent::bundle::TxOut>) -> [u8; 32] {
        use zcash_primitives::transaction::sighash::{PrecomputedSighashData, SignableInput};
        let data = tx.into_data().map_bundles::<SighashAuth>(
            |t| t.map(|b| b.map_authorization(WithSpent(spent))),
            |s| s,
            |o| o,
        );
        *PrecomputedSighashData::new(data)
            .signature_hash(&SignableInput::Shielded)
            .as_ref()
    }

    /// Checks the Sapling bundle of a payment of `amount` to a Sapling
    /// receiver: no spend, two outputs, a value balance of minus the amount,
    /// output proofs that verify, and a binding signature over `sighash`.
    fn verify_sapling_payment(tx: &Transaction, amount: i64, sighash: &[u8; 32]) {
        let bundle = tx.sapling_bundle().expect("no Sapling bundle");
        assert!(bundle.shielded_spends().is_empty());
        assert_eq!(bundle.shielded_outputs().len(), 2);
        assert_eq!(i64::from(*bundle.value_balance()), -amount);
        let vk = crate::params::output_parameters()
            .unwrap()
            .prepared_verifying_key();
        let mut ctx = sapling::SaplingVerificationContext::new();
        for output in bundle.shielded_outputs() {
            let epk = jubjub::ExtendedPoint::from(
                jubjub::AffinePoint::from_bytes(output.ephemeral_key().0).unwrap(),
            );
            let proof = groth16::Proof::<bls12_381::Bls12>::read(&output.zkproof()[..]).unwrap();
            assert!(
                ctx.check_output(output.cv(), *output.cmu(), epk, proof, &vk),
                "an output proof does not verify"
            );
        }
        assert!(
            ctx.final_check(
                *bundle.value_balance(),
                sighash,
                bundle.authorization().binding_sig
            ),
            "the binding signature does not verify"
        );
    }

    /// The script of the funded wallet's first receive address.
    fn funded_script(f: &Funded) -> transparent::address::Script {
        let params = regtest().params().unwrap();
        let address =
            f.w.transparent_receivers(f.uuid())
                .unwrap()
                .into_iter()
                .find(|a| !a.change && a.index == 0)
                .unwrap()
                .address;
        let Some(Address::Transparent(t)) = Address::decode(&params, &address) else {
            panic!("not a transparent address");
        };
        t.script().into()
    }

    /// A payment to a Sapling receiver from transparent outputs alone puts
    /// its change in the Ironwood pool, although the account's viewing key
    /// can receive in the Sapling pool, and its Sapling outputs and binding
    /// signature verify against the signature hash that commits to the
    /// transparent input. Change below the marginal fee fails as dust change,
    /// not as Sapling change.
    #[test]
    fn a_transparent_payment_to_a_sapling_receiver_has_ironwood_change() {
        let f = funded(&[300_000]);
        let est =
            f.w.estimate_transfer(f.uuid(), ALPHA_SAPLING.into(), 50_000, None, None)
                .unwrap();
        // One transparent input, two Sapling outputs, two Ironwood actions
        // for the change.
        assert_eq!(
            (est.paid_pool, est.fee),
            (PaidPool::Sapling, 5_000 * (1 + 2 + 2))
        );
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_SAPLING.into(),
                50_000,
                None,
                est.fee,
                None,
            )
            .unwrap();
        let tx = decode(res.transactions[0].raw.as_ref().unwrap());
        assert_eq!(tx.transparent_bundle().unwrap().vin.len(), 1);
        assert!(tx.ironwood_bundle().is_some(), "no Ironwood change");
        let spent = vec![transparent::bundle::TxOut::new(
            Zatoshis::from_u64(300_000).unwrap(),
            funded_script(&f),
        )];
        let sighash = shielded_sighash(decode(res.transactions[0].raw.as_ref().unwrap()), spent);
        assert_ne!(
            &sighash,
            tx.txid().as_ref(),
            "the signature hash ignores the input"
        );
        verify_sapling_payment(&tx, 50_000, &sighash);

        // Change of 1,000 zatoshis from another output is dust, which the
        // reproposal with dust change allowed tells.
        let g = funded(&[100_000]);
        let fee = 5_000 * (1 + 2 + 2);
        let err =
            g.w.estimate_transfer(
                g.uuid(),
                ALPHA_SAPLING.into(),
                100_000 - fee - 1_000,
                None,
                None,
            )
            .unwrap_err();
        assert!(
            matches!(err, WalletError::DustChange { change: 1_000, .. }),
            "{err:?}"
        );
    }

    /// A send max from transparent outputs alone to a Sapling receiver: no
    /// change, a fee of one input and two Sapling outputs, a Sapling bundle
    /// that verifies against the signature hash committing to the input, and
    /// a status request, because the scan cannot see a transaction with no
    /// shielded part of the wallet's.
    #[test]
    fn a_transparent_send_max_to_a_sapling_receiver() {
        let f = funded(&[100_000]);
        let est =
            f.w.estimate_send_max(f.uuid(), ALPHA_SAPLING.into(), None, None)
                .unwrap();
        assert_eq!(
            (est.amount, est.fee, est.paid_pool),
            (85_000, 5_000 * (1 + 2), PaidPool::Sapling)
        );
        assert_eq!(est.left_behind, LeftBehind::default());
        let res =
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                ALPHA_SAPLING.into(),
                Some(b"all of it".to_vec()),
                est.fee,
                Some(est.amount),
                None,
            )
            .unwrap();
        let created = &res.result.transactions[0];
        let raw = created.raw.as_ref().unwrap();
        let tx = decode(raw);
        assert!(tx.ironwood_bundle().is_none(), "an Ironwood bundle");
        assert_eq!(tx.transparent_bundle().unwrap().vin.len(), 1);
        assert!(tx.transparent_bundle().unwrap().vout.is_empty());
        let spent = vec![transparent::bundle::TxOut::new(
            Zatoshis::from_u64(100_000).unwrap(),
            funded_script(&f),
        )];
        verify_sapling_payment(&tx, 85_000, &shielded_sighash(decode(raw), spent));
        assert!(
            f.w.transaction_data_requests().unwrap().iter().any(
                |r| matches!(r, crate::types::TransactionDataRequest::GetStatus { txid } if *txid == created.txid)
            ),
            "no status request"
        );
        assert_eq!(f.spendable(), 0);
    }

    /// ALPHA_UA reduced to its Sapling and transparent receivers: an address
    /// the wallet pays at its Sapling receiver.
    fn alpha_sapling_ua() -> String {
        let params = regtest().params().unwrap();
        let Some(Address::Unified(alpha)) = Address::decode(&params, ALPHA_UA) else {
            panic!("ALPHA_UA is not a unified address");
        };
        UnifiedAddress::from_receivers(
            None,
            alpha.sapling().copied(),
            alpha.transparent().copied(),
            None,
            None,
        )
        .unwrap()
        .encode(&params)
    }

    /// A fresh wallet database with the account of SEED, as a restore from
    /// the seed makes it, that knows the chain tip.
    fn restored() -> (TempDir, Arc<Wallet>, String) {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("wallet.sqlite");
        let w = Wallet::open(path.to_str().unwrap().to_owned(), regtest(), None).unwrap();
        let account = w
            .create_account("test".into(), SEED.to_vec(), tree_state(99, 0), None, None)
            .unwrap();
        w.update_chain_tip(TIP + 11).unwrap();
        (dir, w, account.uuid)
    }

    /// The output of `txid` in the account's history that pays `amount` in
    /// the Sapling pool.
    fn sapling_output(
        w: &Wallet,
        uuid: &str,
        txid: &[u8],
        amount: u64,
    ) -> crate::wallet::history::TxOutput {
        let record = w
            .transaction(uuid.into(), txid.to_vec())
            .unwrap()
            .record
            .expect("the transaction is not in the history");
        record
            .outputs
            .into_iter()
            .find(|o| o.pool == crate::wallet::history::OutputPool::Sapling && o.value == amount)
            .expect("no Sapling output of the amount")
    }

    /// A payment to a Sapling receiver is recorded under the address the
    /// payment named. Given the raw transaction, a wallet restored from the
    /// seed recovers the Sapling output with the outgoing viewing keys of the
    /// account's viewing key, the ones the builder used for its inputs, under
    /// the Sapling receiver it can see: the bare Sapling address, not the
    /// unified address named. The test supplies the raw transaction; it does
    /// not test how a restore discovers it (in production through the
    /// Ironwood change the scan finds).
    #[test]
    fn a_sapling_payment_from_notes_is_recovered_from_the_seed() {
        let f = ironwood_funded();
        let ua = alpha_sapling_ua();
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                ua.clone(),
                40_000,
                None,
                1_000_000,
                None,
            )
            .unwrap();
        let created = &res.transactions[0];
        let mine = sapling_output(&f.w, &f.uuid(), &created.txid, 40_000);
        assert_eq!(
            (mine.address.as_deref(), mine.to_wallet),
            (Some(ua.as_str()), false)
        );

        let (_dir, w, uuid) = restored();
        w.decrypt_and_store_transaction(
            created.raw.clone().unwrap(),
            Some(created.txid.clone()),
            None,
        )
        .unwrap();
        let recovered = sapling_output(&w, &uuid, &created.txid, 40_000);
        assert_eq!(
            (recovered.address.as_deref(), recovered.to_wallet),
            (Some(ALPHA_SAPLING), false)
        );
    }

    /// A send max from transparent outputs alone to a Sapling receiver has no
    /// shielded part of the wallet's. Given the raw transaction and the
    /// output it spends, recorded as the address walk would record it, a
    /// wallet restored from the seed recovers the Sapling output with the
    /// outgoing viewing key the builder used for transparent inputs. The test
    /// supplies both; it does not test how a restore discovers them (in
    /// production through the history of the transparent address).
    #[test]
    fn a_transparent_send_max_to_sapling_is_recovered_from_the_seed() {
        let f = funded(&[100_000]);
        let res =
            f.w.send_max(
                f.uuid(),
                SEED.to_vec(),
                alpha_sapling_ua(),
                None,
                1_000_000,
                None,
                None,
            )
            .unwrap();
        let created = &res.result.transactions[0];
        assert_eq!(res.amount, 85_000);

        let (_dir, w, uuid) = restored();
        let mut funding = [0u8; 32];
        funding[0] = 1;
        w.put_utxo(Utxo {
            txid: funding.to_vec(),
            index: 0,
            script: f.script.clone(),
            value_zat: 100_000,
            height: 110,
        })
        .unwrap();
        w.decrypt_and_store_transaction(
            created.raw.clone().unwrap(),
            Some(created.txid.clone()),
            None,
        )
        .unwrap();
        let recovered = sapling_output(&w, &uuid, &created.txid, 85_000);
        assert_eq!(
            (recovered.address.as_deref(), recovered.to_wallet),
            (Some(ALPHA_SAPLING), false)
        );
    }

    /// A payment to a Sapling address of the wallet's own seed, which the
    /// wallet never hands out. The wallet that makes it records it as a
    /// payment out: a Sapling output not to the wallet, and nothing of it in
    /// the Ironwood pool. A wallet that finds the note with the account's
    /// Sapling key, here one restored from the seed, records a received
    /// Sapling output, which is in no pool balance, is not spendable, and
    /// counts only in the account's total.
    #[test]
    fn a_payment_to_an_own_sapling_address_is_not_ironwood_funds() {
        use zcash_keys::keys::UnifiedFullViewingKey;
        let f = ironwood_funded();
        let params = regtest().params().unwrap();
        let ufvk =
            UnifiedFullViewingKey::decode(&params, f.account.ufvk.as_ref().unwrap()).unwrap();
        let (_, pa) = ufvk.sapling().unwrap().default_address();
        let own = Address::Sapling(Box::new(pa)).encode(&params);
        let res =
            f.w.send(
                f.uuid(),
                SEED.to_vec(),
                own.clone(),
                40_000,
                None,
                1_000_000,
                None,
            )
            .unwrap();
        let created = &res.transactions[0];
        let change = 265_000 - 40_000 - res.fee;
        let balance =
            |w: &Wallet| w.wallet_summary(None).unwrap().unwrap().account_balances[0].clone();

        let mine = sapling_output(&f.w, &f.uuid(), &created.txid, 40_000);
        assert_eq!(
            (mine.address.as_deref(), mine.to_wallet),
            (Some(own.as_str()), false)
        );
        let b = balance(&f.w);
        assert_eq!((b.ironwood.total, b.total), (change, change));

        let (_dir, w, uuid) = restored();
        w.scan_blocks(tree_state(99, 0), encoded_blocks(100..TIP + 12, 0))
            .unwrap();
        w.decrypt_and_store_transaction(created.raw.clone().unwrap(), None, Some(TIP + 5))
            .unwrap();
        let found = sapling_output(&w, &uuid, &created.txid, 40_000);
        assert_eq!((found.address, found.to_wallet), (None, true));
        let b = balance(&w);
        assert_eq!(
            b.ironwood.total, change,
            "the Sapling note counts as Ironwood"
        );
        assert_eq!(
            b.total,
            change + 40_000,
            "the total leaves the Sapling note out"
        );
        assert_eq!(w.spendable(uuid, None).unwrap().ironwood, 0);
    }
}
