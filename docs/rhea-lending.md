# RHEA lending backend

Design of Caribou's backend for supplying to and withdrawing from RHEA
(Burrow) lending markets through RHEA's cross-chain multichain account
(MCA) route. Background and market research are in
`rhea-lending-research.md`; the funded release-gate procedure is in
[rhea-lending-release-test.md](rhea-lending-release-test.md).

Scope: supply, position display, withdrawal, and sweeps of an MCA's plain
token balance, from the `wallet/appserver` handlers down to a protocol
package. No UI, no borrowing, and supplied funds are never designated as
collateral. Mainnet, plus a simulated deployment for simnet (see Simnet).

## Deployment

| Role | Account | Notes |
| --- | --- | --- |
| Account manager (AM) | `multica.near` | v0.3.4; creates MCAs and holds the identity registry |
| MCA | `rheaNNNNNN.multica.near` | global contract code `FDX6nYTm…` (v0.1.6) on current accounts |
| Lending (Burrow) | `contract.main.burrow.near` | v0.16.2 |
| Relayer and fee collector | `mca-relayer.rhealab.near` | submits `exec`; API at `api.rhea.finance` |
| 1Click verifier | `intents.near` | delivers supplies and receives withdrawals |

Markets are an allowlist in `wallet/rhea/config.go` (USDC, USDT, wNEAR,
ZEC), each with the 1Click asset that means the token held on NEAR.

A business carries no chain or deployment binding. One signed under
another deployment with the same seed (simnet, or a test configuration) is
a valid mainnet signature for the same MCA name and nonce. A sweep's
`GasPayment` needs no receiver, so such a business would pay its fee to
whoever executed it on mainnet, even though its later requests would fail
there. Those signatures only reach the local mock, so the binding is not
added; running simnet with a seed that also controls a mainnet MCA is the
case to avoid.

## Packages

| Package | Role |
| --- | --- |
| `wallet/rhea` | Protocol layer: identity, canonical business encoding, builders and validator, recipient messages, typed views at named blocks, receipt-tree decoding and extractors, relayer client |
| `wallet/asset/eth/evmkey` | EVM key derivation shared with the EVM wallets |
| `wallet/asset/near/nearrpc` | `ViewClient`: views at a block, final block, `EXPERIMENTAL_tx_status` and block headers by hash with archival fallback, cross-endpoint corroboration. The package registers no asset, so core's import of it does not register NEAR or `usdc.near` |
| `wallet/intents` | 1Click client; `CustomRecipientMsg` and `NoAppFee` quote fields |
| `wallet/db` | `RheaOp` and `RheaAccount` records |
| `wallet/core` | Engine (`rhea.go`), supply (`rhea-supply.go`), withdrawal (`rhea-withdraw.go`), sweep (`rhea-sweep.go`), and the 1Click leg rules shared with swaps (`intents-leg.go`) |
| `wallet/appserver` | HTTP handlers (`rhea.go`) |

### HTTP API

All routes are under the authenticated API group.

| Route | Purpose |
| --- | --- |
| `GET /rhea/markets` | Market parameters and rates; a market whose state cannot be read carries the reason as `unavailable` (see USD rates for how it differs from `supplyUnavailable`) |
| `GET /rhea/account` | Discovery status, positions, plain balances, the MCA's unlocked NEAR (`unlockedNEAR`), admission state; with no account, each market's creation fee. A position whose market or balance cannot be read carries the reason as `unavailable`, with its token amounts empty, never zero |
| `GET /rhea/ops` | Every lending operation, newest first, with `retryAt` and `needsAttention` computed when read |
| `POST /rhea/ops/dismiss` | Dismiss an unresolved operation whose evidence is final (see Dismissal) |
| `POST /rhea/ops/override` | Accept an acknowledged policy override for an operation whose evidence has not arrived (see Overrides) |
| `POST /rhea/supply/preview`, `/execute` | Supply from a wallet asset, creating the MCA when needed |
| `POST /rhea/withdraw/preview`, `/execute` | Withdraw supplied tokens to a wallet asset |
| `POST /rhea/sweep/preview`, `/execute` | Move an MCA plain balance into supply or to a wallet asset |

Execute requests echo the bounds of the accepted preview (minimum output,
maximum fee or creation fee) and core rechecks them after re-planning.
Every signature for the lending account requires the app password, taken
from the request or the cached session password.

## USD rates

USD values come from Caribou's ticker rates, the same map the wallet
exposes as its ticker rates. Each market names its ticker (`FiatTicker`):
`USDC`, `USDT`, `NEAR` for wNEAR, and `ZEC`, the same in every deployment.
A ticker's rate averages the fresh fiat rates of every registered asset in
its ticker group, and an asset's rate is fresh while some source has
updated it within the hour. Rate sources fetch only registered assets, so
a ticker is priced only while some asset of its group is registered on the
network. Lending registers no asset itself. The NEAR asset and `usdc.near`
are registered only by a build that includes the NEAR wallet, and
`importall` does not. Without them, USDC is priced through the group's
other members (USDC on Ethereum, Polygon, and so on), and there is no NEAR
rate: wNEAR supplies are unavailable, and the sweep and wNEAR withdrawal
caps use the 1Click catalog price. No ZEC asset is registered, so ZEC has
no rate until one is.

A supply requires a current rate for the market token. Without one,
preview and execute refuse with `no current USD rate for <symbol>;
supplying is unavailable until rates refresh`; execute re-plans, and so
re-reads the rate, before anything is persisted or sent. The rate values
the creation fee line and sets the creation minimum. `GET /rhea/markets`
and the positions in `GET /rhea/account` mark a market without a rate with
`supplyUnavailable` and that reason rather than hiding it, and its
creation fee line carries the same reason as `unavailable`, in place of an
amount. `supplyUnavailable` speaks only to supplies.

The two markers on markets and positions mean different things.
`unavailable` means the entry's chain data was not read at the view's
block: its amounts are empty and its flags (`canDeposit`, `canWithdraw`)
are not readings, so `unavailable` overrides any zero or false value they
show. `supplyUnavailable` means only that the market token's USD rate is
missing, on an entry whose chain data was read and is current.

Withdrawals and sweeps need no rate. Their 2 USD relayer fee cap is priced
at the fee token's ticker rate when one is current (the market token for a
withdrawal, NEAR for a sweep), and otherwise at the token's price in the
1Click catalog (wNEAR for a sweep), provided the catalog is within its
15-minute freshness window and lists the token under its pinned asset ID.
With neither, the withdrawal or sweep is refused with an error naming
both. The preview reports which priced the cap as `feeCapSource`
(`fiatRate` or `catalog`), and a withdrawal's `feeUSD` uses the same
price. Execute re-plans and prices the cap again, possibly from the other
source; the fee must fit the cap at execute as well as the previewed fee.

Quote USD values (`amountInUSD`, `amountOutUSD`, and the operation's
`usdOut`) remain 1Click's own figures. Only new user-initiated operations
read a rate or a catalog price. Reconciliation of existing operations,
admission walks, and receipt recovery never do, so an operation already
signed or funded runs to its outcome while rates are missing.

## Identity and control

The control identity is the EVM wallet key at account 0'
(`m/44'/60'/0'/0/0` of the EVM asset seed), the address Caribou's EVM
wallets share. Derivation version 1 names this choice so a later scheme can
be discovered beside it. A business is signed with EIP-191 over its
canonical JSON (the SDK's key order, no HTML escaping); the business is
bound to the MCA only through its nonce, so the validator re-derives every
request from approved parameters before signing.

## Operations

### Supply

A 1Click swap whose payout is a market token delivered with a
`customRecipientMsg`: to the MCA itself (`BurrowSupply`) when the identity
has one, or to the AM (`BurrowRegisterAndSupply` with a creation
signature) when it has none. The AM's reliable-business templates are pinned byte for byte and
checked at the read block before every supply. Supplies carry Caribou's
application fee; withdrawals and sweeps do not.

The supply that creates the MCA also pays a one-time creation fee, taken
from the delivery. It is presented as its own line, never folded into
another amount (`RheaFeeLine`): the total in the market token, its USD
value, a one-time flag, and two components. `fixed` is the account
manager's `get_create_mca_fee`; `accountFunding` is the new MCA's initial
NEAR balance (`get_mca_init_balance`, also reported in NEAR) valued at the
token's `get_near_value`, rounded up. The supply preview carries the line
as `creationFee`, and execute is bound to its amount (`maxCreationFee`).
Before any amount is chosen, `GET /rhea/account` lists the line for every
market while discovery finds no account (`creationFees`), reports
`creationFeesUnavailable` when discovery cannot conclude, and omits both
once an account exists. Each listed line also carries `creationMinimum`
(amount and USD value), the creation minimum below, computed from the fee
and rate already read with no further requests. A market whose fee cannot
be read, or that has no current USD rate, carries an `unavailable` reason
instead of an amount and no minimum.

The creating supply's guaranteed delivery (the quote's `minAmountOut`)
must reach the creation minimum: twice the creation fee, or the token
amount worth 5 USD at the exact rate (rounded up), whichever is more.
Twice the fee leaves a supply at least the size of the fee at the delivery
floor; the 5 USD term keeps an account from being created for a supply
worth a few cents. The preview carries the minimum as `creationMinimum`
(amount and USD value), and a quote below it is refused with the minimum
named. Execute re-checks the minimum against the committed quote at the
current rate before anything is persisted or sent.

Token-side amounts (delivery, floor, creation fee and minimum) use the
decimals of the token contract's `ft_metadata` at the read block. A swap
catalog that lists the market token with other decimals is refused before
a quote.

Outcomes come from the receipt trees of the delivery transactions 1Click
reports: Burrow `deposit` events and `ft_resolve_transfer` amounts for our
MCA. `SUPPLIED`, `PARTIAL` (the rest refunded into the MCA), `STRANDED`
(refunded into the MCA), or `DELIVERY_UNRESOLVED` (evidence incomplete or
a refund outside the MCA), which stays active and is retried.

A delivery is credited to a supply only when all of these hold:

- it is the verifier's `ft_withdraw` to the recipient with the operation's
  message, in a transaction 1Click reported for the swap;
- that event's `intent_hash` is on the `intentHashes` list 1Click reported
  with the transaction list (a missing or other hash leaves the operation
  unresolved, and so does any other delivery with the same recipient and
  message whose hash is not on the list);
- the amount is at least the accepted floor (`minDelivered`);
- no other operation already claims the transaction or the intent.

The two lists are stored and replaced together (`nearTxHashes`,
`intentHashes`): a change to either, a change to empty included, replaces
both and voids every proof established on the old pair, so an old intent
list never authorizes a new transaction list. Every transaction 1Click has
listed for the supply is also kept (`listedNearTxHashes`), and attribution
reads all of them, not only the current list: a transaction 1Click stops
listing must still be established as something other than another
delivery, and can only block: a delivery is credited only from a
transaction and an intent reported together in the current lists, and a
dropped transaction carrying a delivery to the recipient with the
operation's message keeps the supply unresolved. A later list that drops
or empties the earlier one therefore cannot hide a tree.

A dropped transaction that cannot be read blocks while it may still be
established. It stops blocking once every configured regular and
archival endpoint answers `UNKNOWN_TRANSACTION` for it, checked after
the quote deadline. Only that answer counts: a result, any other RPC
error, a transport failure, a timeout, or an endpoint the check did not
reach leaves it blocking, and so does running with no archival
endpoints, since regular endpoints drop transactions after a few days.
The observation is recorded per transaction (`unknownNearTxs`) with its
check time and the 1Click status and lists current at the time, and the
transaction is not read again while it stays dropped. One that 1Click
lists again is read like any other and its record removed. The record is
an observation under an accepted policy, not proof that the transaction
can never land: a delivery 1Click submits late under that hash, after
every endpoint reported it unknown, would not be attributed to the
supply, which may by then be settled on the rest of its evidence.
Lookups are by hash; on 2026-12-09, `EXPERIMENTAL_tx_status` with
`sender_account_id` `intents.near` returned a transaction signed by
another account from both archival endpoints and from the FastNEAR,
dRPC and near.org regular endpoints. Both archival endpoints are served
by one operator (FastNEAR), so in practice the observation rests on
FastNEAR's archive.

Each list is deduplicated, and one longer than eight entries is not
read. A union over eight entries whose current list is within the bound
reads the current list only: dropped transactions are not read, so the
delivery is never credited, but a final delivery on the current list
makes the supply dismissible (`evidenceFinal`), keeping any MCA it
discovered for the binding check. A status whose
`quoteResponse` names another deposit address, asset, input amount,
recipient, or recipient message than the committed quote is rejected.
The credited delivery is recorded on the operation (`creditedTx`,
`creditedIntent`) under the operation lock in the same write as the
attribution, so of two operations offered the same delivery the first
attributed is credited and the other stays unresolved, whichever order
they are polled in.

The binding rests on 1Click's report. A status for one of the wallet's
supplies that copies both lists of another supply with the same recipient
and message (two supplies to one MCA) credits that delivery to whichever
operation is attributed first; the claim keeps it from being counted
twice, but not from being recorded on the wrong operation. Receipts cannot
tell the two apart, since the swap's deposit address does not appear on
NEAR.

A creating supply compares the account manager's fee events with the
previewed creation fee; fees above it are noted on the operation and
raised once as a warning notification. They do not change the outcome,
which is read from what reached Burrow.

A `REFUNDED` or `FAILED` status with no transactions is adopted, unless
1Click listed NEAR transactions for the supply at some earlier poll
(`sawNearHashes`, recorded before a later status can replace the list and
kept across restarts). A delivery may then have run, so no terminal leg
state ends the operation without receipt attribution: a reported
`REFUNDED` or `FAILED`, whatever its list, a `FAILED` inferred locally
when the deadline passes, and an inferred state reaching its retirement
horizon all go through receipt attribution first. While a supply is
attributed, the status each 1Click read reports is recorded on the leg.

The operation can end on either of two grounds:

- `REFUNDED`: the delivery is located in the current lists and returned
  to the verifier in full (`verifierRefunded`), with no receipt showing
  the recipient kept tokens;
- 1Click's report: 1Click reports `REFUNDED` in the current pass, the
  supply's union of listed transactions is complete, and every
  transaction it holds, current and dropped, is read final and fully
  reported or recorded unknown on every endpoint, with none carrying a
  withdrawal to the recipient with the operation's token and message,
  under any intent. `reportedEnd` records the status, the time, the
  lists read, and the transactions excluded as unknown.

A reported `FAILED` with the same evidence does not end the supply. The
listed transactions show the deposit reached 1Click, and `FAILED` does
not say it was returned, so 1Click may still recover the swap and
deliver. The supply stays `DELIVERY_UNRESOLVED` and polled, with its
evidence final (`evidenceFinal`), and a later delivery is attributed as
usual. Final evidence does not bypass the creation-dismissal rules: a
creation supply with no MCA keeps the creation guard, cannot be
dismissed, and gets no no-account proof; the creation-guard override
(see Overrides) is its release.

The operation's own deposit, when listed among the NEAR transactions, is
no exception to these rules: it is read with the refund address as
the sender (the account that sent it), and must be final, fully reported
and free of such a withdrawal. Having
sent it does not establish that its receipts are final or complete. A
pending or unreadable deposit keeps the operation unresolved. The union
is complete (`listedComplete`) when it has been kept since the wallet
first observed a transaction list for the supply. Complete means
observed: status reads can be up to two hours apart while attribution
backs off, and a list 1Click published and replaced between two reads is
never seen. A supply that saw transactions
before the union was kept (`sawNearHashes` with no union) has lost its
earlier lists and never gets the mark, so it is never ended this way: a
new list naming only final, non-delivering transactions could hide a
delivery in a lost one. Such a supply stays unresolved and keeps polling.

The ending on 1Click's report trusts that report. Receipts show that no listed
transaction carried the delivery, but a delivery in a transaction 1Click
never listed cannot be ruled out on chain; that is the same trust already
given to a terminal status that lists no NEAR transactions. The ending
records no ledger events, and a creation supply ending this way no longer
holds the creation guard or blocks sweeps of its token. It is stored only
if, under the operation lock, the supply is still attributed, its union
is still marked complete, and its recorded status, both lists, the union
and the recorded exclusions still match the ones read; otherwise
nothing is stored and the next pass reads again. Once stored it is never
moved back to receipt attribution, after a restart included.

A status inferred locally or made final by retirement is not 1Click's
report and never ends the operation this way, and neither does a reported
status when any listed transaction is pending, unreadable, or carries a
delivery: the operation stays `DELIVERY_UNRESOLVED`, its evidence not
final, keeps polling, and a creation supply keeps holding the creation
guard. The `received` mark (the recipient kept tokens) is recomputed from
the current lists like the refund proof, and a list change clears both.

Only one creation supply per identity may be unresolved at a time, so a
second creation cannot race the first to the AM. A creation supply in
`DELIVERY_UNRESOLVED` stops holding that guard, and stops blocking sweeps
of its token, once it carries a no-account proof (`noAccountProof`):

- 1Click reports a list of NEAR transactions, every one is read final and
  fully reported, and exactly one carries the operation's message;
- that delivery created no MCA;
- the quote deadline has passed;
- a final block above every block of the delivery transaction exists at
  which a quorum of RPC endpoints (see Endpoint quorum) reports no MCA for
  the identity.

Any read failure, too few answering endpoints, or one endpoint reporting
an account leaves the guard in place. A change in the reported transaction list voids the proof, a
change to an empty list included, and a proof is established only from a
list read from 1Click in the same pass, never from a stored one. The
residual risk is a delivery 1Click starts after reporting the list, past
its own deadline; the proof cannot rule that out, and a later creation
would then race it.

A creation supply with no matched delivery (1Click reports `SUCCESS` with
an empty list, no reported transaction carries the delivery and 1Click
reports no `REFUNDED` or `FAILED`, or a reported hash stays unreadable)
gets no no-account proof, however long
ago its deadline passed, and keeps holding the creation guard: it polls,
cannot be dismissed, and blocks a second creation supply for the
identity. Releasing the guard on time and the absence of an account
alone was considered and rejected, because a second creation does not
fail safely. The account manager refuses a creation delivery for an
identity already bound (`ft_on_transfer` panics with "Wallet error:
Already bound"), the token refunds the whole amount to the verifier, and
the verifier's `ft_resolve_withdraw`
([source](https://github.com/near/intents/blob/6924f8104f821cc3830abfa0bcd607258d1aa182/contracts/defuse/src/contract/tokens/nep141/withdraw.rs#L157-L194))
credits it back to the intents account that signed the withdrawal. In the
captured 1Click swaps that is a per-swap intents account, not the user's
origin wallet. On mainnet, a refused 1Click-shaped creation delivery of
0.629935 USDT (transaction
`AVTMzmJR3GDN8zemr1XqY95ssB1Tot5nxstxu4EVFLm5`, 2026-11-16; no linked
1Click status) was re-credited to the withdrawing intents account
`87f8cce189bdacb3c6b31b5ba6553541992c0a55c3511a279e2ab0d1e70959c4`, whose
balance of the token was still 629935 at the final block 23 days later.
Which party operates that account is not proven, and no refund to the
origin wallet is established, on chain or off. Whichever of two creation
deliveries lands second is refused the same way, so a delayed first
delivery landing after a second creation would leave one deposit outside
the user's wallet, with no established path back to it. The guard stays
until evidence settles the supply, or until the user accepts the
creation-guard override with that risk acknowledged (see Overrides).

### Withdrawal

A relayer business: `simple_withdraw` of the relayer fee, an optional MCA
token registration, an `execute` `Withdraw` of `max_amount` (the net
amount in internal units; the fee leaves supply through `simple_withdraw`),
then, after two blocks, registration of and
`ft_transfer` to a committed 1Click deposit address that pays the wallet.
The quote's refund address is the MCA.

The largest withdrawal offered is one token unit below the plain supplied
balance net of the fee: Burrow's conversion from shares to tokens can
leave a withdrawal of the full balance one unit short, which the
`ft_transfer` of the full amount would then take from the MCA's plain
balance.

The MCA pays the business's storage deposits (0.00125 NEAR each: two
when the MCA registers with the token, otherwise one) from its unlocked
NEAR, and a withdrawal is refused, naming the MCA to fund, when that
balance is below the deposits plus 3 yoctoNEAR of `ft_transfer` deposits.

### Sweep

A relayer business that moves an MCA plain token balance: a `GasPayment`
in native NEAR from the MCA's own NEAR balance, then either
`ft_transfer_call` to Burrow with `msg: ""` (back into supply) or
registration of and `ft_transfer` to a committed 1Click deposit address.

The balance swept is read at a final block. Part of it may be attributed:
tokens that operations' verified transfers left in the MCA (see Stranded
ledger). The rest is recovered balance, owned because the MCA is bound
to the identity, with origin unknown. The preview replays the ledger
through the height of the block the balance was read at, inclusive, so a
movement after that block never counts against the balance read. The
attributed figure is an estimate of provenance, not a balance. It never
changes what is swept, which is bounded by the balance read at the final
block.

### Stranded ledger

The attributed figure for an MCA and token is derived from ledger events
stored on the operations (`ledger`). Each event is one verified NEP-141
transfer of the token into (a credit) or out of (a debit) the MCA's plain
balance, read from a final, fully reported receipt tree. It is placed at
the height of the block holding the receipt that logged the transfer.
Events are gross: one per transfer, never a net. They come from the
receipt subtree of the call each phase attributes:

- a supply's delivery: the transfer into the MCA (or, for a creation,
  from the account manager into the new account), the supply transfer
  out to Burrow, and Burrow's return of what it did not use
  (`ft_resolve_transfer`). A supply's `STRANDED` amount therefore becomes
  available at the return's block, not at the delivery's;
- a withdrawal's exec: Burrow's transfer into the MCA and the transfer
  out to the deposit address;
- a sweep's exec: the transfer out, and any return into the MCA at its
  own block;
- a withdrawal's or sweep's 1Click refund: the payout's transfer into
  the MCA, at the payout receipt's block, never at the exec's.

The amounts recorded as `stranded`, `drawnFromAccount` and
`execMovement` describe the same transfers and are never applied as
events. A return reads from the token's refund transfer event, which
NEP-141 tokens log in `ft_resolve_transfer`; a token that did not log it
would leave the return uncounted, which understates. Supply deliveries
and 1Click refunds carry no relayer nonce, which is why the ledger
follows chain order rather than nonce order.

The replay applies the events of every operation in block order. A
credit adds a record owned by its operation. A debit takes from the live
records, oldest first, part of the last one included. Any excess took
tokens no record names (recovered balance) and is discarded. Receipts of
different transactions in one block execute in an order the tree does
not report, so within a block credits apply before debits, and ties go
by event key. Among the possible orderings of the observed events that
choice is deterministic and gives the lowest aggregate total. It bounds
nothing beyond the observed events: a debit outside the wallet's view
(a transfer from the MCA that no attributed operation reports) is not in
the ledger, so the total is a provenance estimate, not a balance, and
the preview never counts more than the balance read as attributed. The
split between records (which record a debit took from, or which of a
withdrawal's own credit and older records its transfer out took) is
bookkeeping, not proof of which units remain; only the total is relied
on. Because events sit at their own blocks, the result
does not depend on the order operations are attributed in: a supply
delivered after a draw is never taken by it, a refund paid after a later
draw is not consumed by it, and a credit attributed after the sweep that
moved it is still taken by that sweep's earlier debit. A sweep's return
of tokens that no record named becomes a record of its own: a verified
transfer into the MCA, whatever the tokens' origin.

Each event's key is the receipt that logged the transfer, the log's
position in it, the item's position in the event's data, the token, and
the MCA. The same transfer seen again (through a repeated hash, a
reattribution, another operation, or overlapping subtrees) is one event,
applied once. An event whose key is already recorded with different
contents, on any operation or earlier in the same phase, is refused:
the whole phase is validated before anything is stored, so it stores
nothing. A later phase (a refund after an exec) adds its events and
never removes earlier ones, so a stale or repeated attribution cannot
erase a complete event set.

Heights come from a header lookup of the exact receipt's block hash,
falling back to the archival endpoints for a block the regular endpoints
no longer serve. The returned header must carry the requested hash and a
valid height. Heights are read and cached by hash outside the operation
lock, each lookup bounded in time. A transfer whose receipt names no
block, or whose block's height cannot be read, fails the phase: its
outcome is not stored and the pass is retried, so an operation is never
terminalized or dismissed with events missing. Nothing falls back to
height 0, write time, or nonce. A matching header establishes the
block's height only; the receipt's contents rest on the endpoint that
reported the tree, as all attribution evidence does.

The MCA must cover the fee and the business's attached deposits from its
unlocked NEAR (balance less storage staking), without counting the deposit
the relayer attaches to `exec`, which the signature does not bind. A
refusal names the MCA and the NEAR it needs. MCAs are created with about
0.1 NEAR and a sweep costs about 0.002 NEAR.

The signed request's `attach_deposit`, which the relayer attaches to
`exec`, is 0.00125 NEAR per storage deposit the business pays: two for a
withdrawal that registers the MCA, one for any other withdrawal or a sweep
out, and none for a sweep into supply. The RHEA frontend sends 2.5e21 for
a registering withdrawal.

### States

| Kind | Path |
| --- | --- |
| Supply | 1Click leg states, `DELIVERED`, then `SUPPLIED`, `PARTIAL`, `STRANDED`, `DELIVERY_UNRESOLVED`, or `REFUNDED` on 1Click's report once no listed transaction carries the delivery |
| Withdrawal, sweep out | `SIGNED`, `SUBMITTED` or `SUBMIT_UNKNOWN`, then `DELIVERING` (1Click leg) to `WITHDRAWN` (or `WITHDRAWN_FROM_ACCOUNT` when part of the transfer came from the MCA's plain balance), or `REFUNDED` to `STRANDED`; a sweep out is `EXECUTED` while its evidence is unresolved |
| Sweep into supply | `SIGNED`, `SUBMITTED` or `SUBMIT_UNKNOWN`, then `SUPPLIED`, `PARTIAL`, or `EXEC_FAILED`; `EXECUTED` while the exec's evidence is missing or contradictory |
| Any relayer business | `NOT_EXECUTED` (nonce unconsumed past the deadline, or consumed by a different business), `EXEC_FAILED` (nothing reached the deposit address), `NONCE_CONSUMED_UNATTRIBUTED` (nonce consumed, no exec carrying the business or provably superseding it found) |

A refunded withdrawal or sweep leg is not terminal: the refund returns to
the MCA and must be attributed first.

`evidenceFinal` marks an unresolved operation (`DELIVERY_UNRESOLVED`,
`EXECUTED`, `REFUNDED`) whose state rests on evidence that rereading cannot
change: every transaction involved was read final and fully reported.
`NONCE_CONSUMED_UNATTRIBUTED` never rests on final evidence and cannot be
dismissed (see Relayer submission): reaching the end of the relayer
history proves nothing, since the nonce may have been consumed outside the
relayer or by work the history does not index, and an exec at the nonce
that is neither the operation's nor a provably different business may be
the operation's business re-encoded. It is resolved only by evidence: the
operation's own exec, once found, is attributed, and a superseding exec
ends it `NOT_EXECUTED`. The unattributed-nonce override (see Overrides)
acknowledges the condition and resolves nothing; monitoring continues.

While a withdrawal or sweep is `NONCE_CONSUMED_UNATTRIBUTED`, each pass
also records when a quorum of endpoints first corroborated the nonce
consumed at a final block (`relayer.nonceConsumedAt`; the consuming exec,
and so its block, is unknown) and reads 1Click's status for the leg's
deposit address (`leg.unattributedStatus`). The first status other than
`PENDING_DEPOSIT` is logged and raised once as a warning notification,
saying 1Click reports that status for the address and that funding and
the exec remain unverified: `KNOWN_DEPOSIT_TX` can be no more than a
transaction hint, and `FAILED` or an unrecognized status proves no funds
arrived. Both are shown and nothing more: even a funded address does not
identify the exec that funded it, so neither drives attribution, ledger
events, amounts, or the leg's state, and the search for the exec goes
on.

### Dismissal

`POST /rhea/ops/dismiss` (core `RheaDismissOp`) ends an unresolved
operation whose evidence is final. Dismissing moves no funds and changes
no amounts, refunds, notes, or ledger events: the operation leaves the
active set, stops polling, releases any guard it held, and records the
time and a note (`dismissal`). The note, also sent as the notification,
says "Dismissing moved no funds", repeats the operation's last notes
(where its tokens went, or that they came back) and, for an unattributed
refund or a creation supply's binding, says what that means. Dismissing a dismissed operation
returns it unchanged. The final check and the write happen under the
operation lock, and every later update of a dismissed operation is
refused, so a poll that read the operation before the dismissal cannot
overwrite it or make it active again. Backoff and resubmission schedules
are cleared under the same lock, and a pass that finishes afterward
reloads the operation and schedules nothing for it. The same holds after
any move to a state whose pass reads no attribution backoff (a 1Click leg
in flight, for one): backoff is scheduled and shown (`retryAt`) only for a
supply being attributed, a withdrawal or sweep resolving its submission, a
sweep in `EXECUTED`, and a leg in `REFUNDED`.

A creation supply can be dismissed only once it can no longer create an
account: with its no-account proof, or, when its delivery named an MCA,
once a quorum of endpoints (see Endpoint quorum) reports the account
manager binding the identity to that MCA at a final block, none reporting
null or another account (`dismissal.binding`). The MCA recorded on the
operation alone is not proof: it can name the receiver of a transfer that
was refunded in full. The binding is read outside the operation lock;
the operation is then reloaded under the lock and dismissed only if its
state, evidence, and MCA are unchanged. A creation supply with neither
stays (see Supply).

Dismissal has no accounting effect: an operation's ledger events were
recorded from final receipts when it was attributed, and stay as they
are. A withdrawal or sweep leg in `REFUNDED` whose refund could
not be attributed records no `STRANDED` funds for it: the refund was not
shown to be in the MCA, so any of it there is counted as recovered
balance, which a sweep of the whole balance moves.

### Overrides

`POST /rhea/ops/override` (core `RheaOverrideOp`, body `id` and
`acknowledge`) accepts a policy override: an acknowledged risk in place of
evidence that has not arrived. An override is not evidence. It is kept
apart from dismissal and sets no `evidenceFinal`, `noAccountProof`, or
`dismissal`; it changes no state, amounts, or ledger events, and stops no
polling. The call
requires the acknowledgement value for the operation's override kind, and
without it the error names the financial risk. The conditions that need
no network read are checked under the operation lock, the network reads
run outside it, and the operation is reloaded under the lock. The
override is stored only if its eligibility and evidence are unchanged:
state, MCA, notes, final mark, transaction and intent lists, leg status
and deadline, the unattributed status, the exec hash and batch, the
consumed-nonce time, the transactions recorded unknown on every
endpoint, and the number of ledger events. For the creation
guard, the 1Click status read must also list the transactions and intents
the supply was last attributed from (`override`: kind, time, note, and the
conditions observed: the quote deadline, the 1Click status read, and per
kind the first consumed-nonce observation or the block of the no-account
read). It is shown in `GET /rhea/ops`, logged, and sent as a warning
notification. Overriding an overridden operation returns it unchanged.

| Kind | Operation | Conditions | Acknowledgement | Effect |
| --- | --- | --- | --- | --- |
| `unattributed_nonce` | A withdrawal or sweep with a 1Click deposit address, in `NONCE_CONSUMED_UNATTRIBUTED` | The quote deadline and `relayer.nonceConsumedAt` both more than 24 hours past; 1Click reports the deposit address `PENDING_DEPOSIT` when the override is accepted, or has no status for it (HTTP 404, recorded as `NO_STATUS`): 1Click may stop answering for an expired address, and its 404 is not proof that nothing was deposited | `accept-unattributed-exec-risk`: the unattributed exec may have spent the MCA's tokens | Records the acknowledgement only; the operation stays active, the exec is still searched for, and a late exec is attributed with its leg and ledger events |
| `creation_guard` | A creation supply being attributed (`DELIVERED` or `DELIVERY_UNRESOLVED`) without a no-account proof | 1Click reports a terminal status; the quote deadline more than 72 hours past; a quorum of endpoints reports no MCA for the identity at a final block | `accept-refused-creation-risk`: a delayed delivery from the old swap could land, and a second creation supply's delivery would then be refused by the account manager and stranded at the intents account that withdrew it | Releases the creation guard only; the supply stays active and is still attributed and accounted, and blocks sweeps of its token until its effects on the MCA are settled (see below) |

A creation supply whose guard was released this way blocks sweeps of its
token, in any MCA, while it is attributed, and an MCA bound to the
identity is not enough to lift that: the overridden delivery may itself
have created the MCA, with its receipts still running. It stops blocking
once its effects are settled: another creation supply of the same
identity, derivation version and account manager is credited with
creating the sweep's MCA (`SUPPLIED`, `PARTIAL` or `STRANDED`, naming that
MCA), so a late delivery of the old swap is refused "Already bound" and
cannot change the MCA's balance; or its own evidence is final
(`evidenceFinal`) on trees read final and names no MCA: its union is
within the bound, complete, and holds no transaction recorded unknown on
every endpoint, so none of its receipts can still run. A recorded
unknown transaction does not count as a final tree: a delivery landing
under that hash later could still create the MCA.

`needsAttention` in `GET /rhea/ops` marks an active operation whose state
needs the user: `DELIVERY_UNRESOLVED`, `EXECUTED`,
`NONCE_CONSUMED_UNATTRIBUTED`, and any operation whose evidence is final
and awaits dismissal. An override clears it only for the reason it
acknowledged: `unattributed_nonce` clears it while the operation is still
`NONCE_CONSUMED_UNATTRIBUTED`, and a later unresolved state needs
attention again. The creation-guard override acknowledges the guard, not
the unresolved delivery, and clears nothing. It is computed when read and
never stored.

A sweep back into supply has no 1Click leg and so no deposit address to
read; it has no override and stays `NONCE_CONSUMED_UNATTRIBUTED`. Its
exec, if late, still matters: gas and relayer fees can leave the MCA.

## Evidence rules

Conclusions that something happened, or did not, come only from finalized
evidence:

- a transaction tree is used only when it is final, every receipt has an
  outcome, and every receipt the outcomes name is present;
- the status returned must describe the hash requested;
- evidence for a call is read from that call's own receipt subtree, so
  sibling work in the same transaction (another account's identical fee
  transfer, for example) is never credited to it;
- every transaction 1Click reports must be established before a refund is
  attributed; one unreadable hash keeps the operation unresolved. Every
  reported hash is looked up (`EXPERIMENTAL_tx_status`) with
  `sender_account_id` set to `intents.near`, and the configured endpoints
  answer such a lookup for a transaction signed by another account too: a
  relayer-signed `exec` was returned by both archival endpoints, and a
  transaction signed by an unrelated account by all three regular
  endpoints (checked 2026-12-09). A foreign signer alone therefore does
  not leave a hash unreadable;
- negative conclusions about discovery are corroborated across RPC
  endpoints, since responses are unauthenticated;
- a negative that ends or releases something (`NOT_EXECUTED`, either from
  an unconsumed nonce or from supersession, the no-account proof, and the
  absence of an account before a creation supply) needs at least two
  answering endpoints and no disagreement (see Endpoint quorum);
- the Burrow amounts that enter available liquidity
  (`margin_pending_debt`, `reserved`, `prot_fee`) must be present in a
  market's view: a missing one fails the read rather than counting as
  zero.

### Relayer submission

The signed request is persisted before any network call. A business is
refused while another on the MCA may still be admitted, and when another
operation on the MCA, other than a `NOT_EXECUTED` one, already used its
nonce. A lost reply is
`SUBMIT_UNKNOWN`: before the deadline the identical request is resubmitted
at most once a minute (it cannot execute twice). Relayer error text, in
errors and on the operation (`relayerError`), is made printable (invalid
UTF-8 replaced, line breaks and control characters turned to spaces) and
cut to 512 bytes. After the deadline plus
two minutes at a final block, an unconsumed nonce is `NOT_EXECUTED`,
flagged unconfirmed until U5 is checked. Since `NOT_EXECUTED` is terminal,
a quorum of RPC endpoints (see Endpoint quorum) must give that final block
the same hash, height, and timestamp, and report the signed nonce
unconsumed at it; a disagreement or too few answering endpoints defers the
conclusion to a later pass. One endpoint's block time alone never retires
a signature that can still execute. Execute claims the submission
before the `SIGNED` operation is stored, and the poller claims it before
every resubmission, so two submissions of one operation are never in
flight together.

An exec counts as the operation's when its business is canonically
identical to the signed one, its `signer_wallet` names the signing wallet
(same kind; an EVM address compared without regard to hex case), and its
signature recovers to the signing identity. Recovery accepts the encodings
a relayer may re-emit: a `0x` prefix, either hex case, a raw 0/1 recovery
byte, and the high-s form of the same signature. A failed exec of the same business (an identical
resubmission rejected after the original executed) is skipped in favor of
the admitted one.

A business admitted at the operation's nonce, in a transaction read final
and fully reported, supersedes the operation when it provably differs:
its business canonicalizes, its canonical bytes differ from the signed
ones, and its signature recovers, over its own canonical bytes, to the
exec's own `signer_wallet` (an EVM wallet, compared without regard to hex
case): the operation's identity or another wallet registered on the MCA. The signed business can then never be admitted, and
once a quorum of RPC endpoints reports the MCA's nonce above the signed
one at a final block, the operation is `NOT_EXECUTED`, with the
superseding exec (`supersededBy`) and the SHA-256 of its canonical
business (`supersedingBusiness`). The quorum proves that the nonce is
gone, not which business used it: the superseding transaction is read
from one endpoint, which is the trust limit attribution of success also
rests on. Any other exec at the nonce proves nothing: one that cannot be
canonicalized, one whose signature recovers to no identity or to a key
other than its `signer_wallet` (the operation's own business re-encoded
with an extra member recovers to an unrelated key), one signed for a
wallet kind whose signatures Caribou does not recover (only EVM is), or
one carrying the signed bytes under a signer wallet that does not match. When the nonce is consumed and no exec
is attributable, the operation is `NONCE_CONSUMED_UNATTRIBUTED`, never on
final evidence; a relayer transaction in the history that cannot be read
is an error, never an absence.

Unresolved operations back off: the delay doubles from 30 seconds to two
hours and covers every network read of the retry (relayer batch status,
1Click status, history, and transactions), so an operation that never
resolves costs a few reads every two hours. A failed pass (an endpoint
error, for example) backs off the same way; a business that may still be
admitted backs off at most a minute, so its submission is followed
promptly once the failure clears. A state change restarts the delay. An
operation that is backing off shows the time of its next attempt as
`retryAt` in `GET /rhea/ops` and the account view; it is computed when
read and never stored. Each new delay is logged once with the operation,
the delay, and the reason, at debug level, or as a warning when the
reason is an error.

### Endpoint quorum

Ordinary reads and transaction broadcasts use the regular mainnet
endpoints, `free.rpc.fastnear.com`, `near.drpc.org` and
`rpc.mainnet.near.org`, one at a time with failover (a broadcast goes to
the active endpoint only). Quorum reads use a separate voter list:
FastNEAR (`free.rpc.fastnear.com`), dRPC (`near.drpc.org`) and Intear
(`rpc.intea.rs`). When checked on 2026-12-10 these were three different
operators. `rpc.mainnet.near.org` is not a voter: its `status` reported
node keys shared with FastNEAR's endpoints, so it would likely be a second
FastNEAR vote. Those observations do not guarantee independent
infrastructure. Intear votes and never takes ordinary reads or
broadcasts: an earlier evaluation saw it answer 429 to keyless `tx` and
`send_tx` calls, and a refused broadcast there would be recorded as
ambiguous rather than refused. Transactions older than the regular
endpoints keep are read through two archival endpoints,
`archival-rpc.mainnet.fastnear.com` and `archival-rpc.mainnet.near.org`,
which were observed to be one operator's node pool; they never vote. The
lists are fixed per network.

A corroboration asks all three voters concurrently, waits for
every one under one overall deadline of 15 seconds, and never returns on
the first answers. An endpoint listed twice (compared without regard to
scheme and host case, a default port, or a trailing slash) is asked and
counted once. Each of the three votes. An endpoint abstains when it fails
at the transport or HTTP layer, misses the deadline, does not serve the
method, or reports its own condition rather than the chain's: a
top-level `INTERNAL_ERROR`, or the cause `UNKNOWN_BLOCK` (it has not seen
the block yet), `GARBAGE_COLLECTED_BLOCK`, `UNAVAILABLE_SHARD`,
`NOT_SYNCED_YET`, `NO_SYNCED_BLOCKS` or `TIMEOUT_ERROR`. Each reply is
judged by its own error, so the deadline passing never sets aside an
answer that arrived. Any other answer counts: a JSON-RPC error with any
other cause (a chain answer such as `UNKNOWN_ACCOUNT` or a contract
error, or a cause the client does not recognize), a malformed result, an
answer for another block hash or height, a malformed nonce, or a
disagreeing value fails the corroboration rather than being set aside. At least two endpoints must
answer and every answer must agree. Fewer answers mean the conclusion is
retried on a later pass; the quorum is never lowered to fit the endpoints
that answered. The simnet harness runs one node, which is the only
configuration where a single answer suffices.

So one endpoint that is down, rate-limited, lagging or unhealthy no longer
blocks a negative, and one endpoint that misreports cannot make one; two endpoints
agreeing on a false answer while the third abstains still can.

### Withdrawal attribution

From the exec's subtree: the amount sent from the MCA to the deposit
address (any amount funds the 1Click leg, which is then tracked whatever
else failed), the fee (credited only with Burrow's `withdraw_succeeded`
for the MCA in the subtree), and transfers from Burrow into the MCA less
what was sent, recorded as `STRANDED`. Burrow's events must account for
everything transferred; a discrepancy is noted on the operation.

When more was sent than Burrow moved into the MCA (its withdrawal failed
or delivered less), the difference came from the MCA's plain balance and
stayed supplied. The operation records it (`drawnFromAccount`) and ends
`WITHDRAWN_FROM_ACCOUNT` instead of `WITHDRAWN` when the leg succeeds.
That plain balance may have been other operations' `STRANDED` tokens.
The total is a summary; the ledger applies the exec's transfers in and
out at their blocks, and the transfer out takes from the records live at
that block (see Stranded ledger).

### Sweep attribution

Also from the exec's subtree, and terminal only on positive evidence. A
sweep out is `DELIVERING` once anything reached the deposit address and
`EXEC_FAILED` only when a step failed and none of the token left the MCA.
A sweep into supply needs exactly one resolution of the MCA's transfer to
Burrow for the signed amount, with Burrow's `deposit` event equal to the
amount used: all used is `SUPPLIED`, part `PARTIAL`, none (returned in
full) `EXEC_FAILED`; a failed transfer with nothing leaving the MCA is
also `EXEC_FAILED`. Missing, ambiguous, or contradictory evidence leaves
the sweep `EXECUTED`, active and retried with backoff. Every attribution
records the exec movement of the token through the MCA (`execMovement`),
gross out and returned, from the same subtree, as a summary of its ledger
events.

### Refund attribution

A refunded leg becomes `STRANDED` only when 1Click reports the refunded
amount, exactly one verifier payout (`dip4` `ft_withdraw`) of the token to
the MCA for that amount was made with no message (so no MCA code ran on
receipt), the NEP-141 transfer for it is in the payout's subtree, and no
transfer of the token out of the MCA appears in any reported transaction.
A reported list longer than eight transactions is not read, and no
prefix of it is credited. The payout shape for a NEAR-origin deposit is
assumed, not yet observed; a different shape leaves the refund
unattributed, which fails closed.

## Admission gate

Every relayer business (withdrawal, sweep) requires all of:

1. no local operation for the MCA is `SIGNED`, `SUBMITTED`, or
   `SUBMIT_UNKNOWN`;
2. finalized chain time is past the account's first-seen chain time plus
   ten minutes plus a two-minute margin, and the host clock is within two
   minutes of chain time (signed deadlines are five minutes after the
   read block's timestamp; the validator refuses more than ten);
3. every nonce below the current one is verified: starting from the
   account's persisted verified prefix (nonce 0 for a new record), each
   nonce up to current − 1 maps to an exec found through the relayer
   history and read on chain, whose transaction is final and complete;
   the verified prefix advances and is persisted;
4. for a sweep, no supply of the same token is `DELIVERED` or
   `DELIVERY_UNRESOLVED` (a pending delivery can still change the
   balance).

A gap in the nonce chain (a nonce consumed outside the relayer) leaves
admission unresolved. When every unverified nonce belongs to a local
operation, the reason names those operations as the last ones awaiting
verification instead. Once a local operation's exec at the checkpoint
nonce is read admitted, final, and complete, the checkpoint moves past
it; it never moves across a gap, so execs completing out of order wait
for the walk.

The walk bounds the relayer-submitted records it reads from the chain
(2,000, one transaction status each) separately from the records of every
type (10,000) and the pages (200), whatever page count the relayer
reports. It stops early only when every needed nonce has final, complete
evidence and an exec below the checkpoint has been seen; a walk from zero
reads the whole history. An exec of a business signed by one of this
wallet's identities that matches no local operation (same MCA, nonce, and
canonical business) is recorded on the account record and shown on the
account view (`foreignExecs`, at most 16): it indicates another
installation on the same seed or a restored database. It does not close
the gate.

## Fees

| Business | Fee | Caps |
| --- | --- | --- |
| Withdrawal | relayer `GAS_FEE` for the token plus 0.00125 NEAR per storage deposit at `get_near_value`, paid from supply | 2 % of the net amount and 2 USD at the token's ticker rate, or its fresh 1Click price without one |
| Sweep | `GAS_FEE` for `near` plus 0.00125 NEAR per storage deposit, as a native NEAR `GasPayment` | 2 % of the swept amount (fee valued at `get_near_value`) and 2 USD at the NEAR ticker rate, or the fresh 1Click wNEAR price without one |

Fees round up and net amounts round down in integer arithmetic. The USD
cap converts at the exact value of its price and rounds down, so the cap
is never worth more than 2 USD at that price. The caps guard
against a poisoned relayer configuration; they are not tuned from
observed acceptance. `get_near_value` is a rate configured on the AM
(3 USDC per NEAR at every reading so far), not a market price, so the 2 %
check on a NEAR-denominated fee is approximate.

The relayer configuration lists `GAS_FEE` for several tokens, and the MCA
code has a `GasPaymentAction { token_id, amount }`. A scan of every MCA's
relayer history on 2026-11-17 (5,486 records, 744 batches) found 37
`GasPayment` requests: 18 in native NEAR, 17 in `wrap.near`, and 2 in
`lst.rhealab.near`. The token payments are on early accounts such as
`rhea000025` (deadlines in August 2026, one in an older business format)
and pay for withdrawals of `lst.rhealab.near`. None is in USDC, USDT, or
ZEC. Sweeps use native NEAR, which is observed for every market and needs
no token balance beside the one swept.

## Recovery

After a seed-only restore, login derives every identity version and looks
each up on the AM; positions, plain balances, and the nonce are read at a
final block and reported as recovered holdings. In-flight operations from
the previous installation are not recovered. The first sighting records
the account's first-seen chain time, which starts the admission window.
Concurrent installations of the same seed are not supported for lending.
The creation guard is local, so two installations that both see no
account can both send a creation supply. The account manager binds the
identity on the first delivery that lands and refuses the second
(`Already bound`); the second delivery's tokens are credited back to the
intents account that withdrew them, not the origin wallet (see Supply),
and no refund to the origin wallet is established.

## Recovery limitation: execution outside the relayer

Recovery and attribution follow only `exec` transactions submitted by the
relayer. The deployed MCA code (v0.1.6; the source is private) also
exports `on_auth`, the hook `intents.near` calls for an `auth_call`
intent, and `execute_zcash_business`, and its identifiers include a
business-with-signature message type. How these entry points authorize a
business is not established from the code alone, and no execution through
them has been observed on the accounts sampled.

If a business can run through such an entry point, it consumes a nonce in
a transaction that is not a relayer `exec`. Signed requests are public
once submitted (the relayer's batch endpoint returns them without
authentication). Such an execution runs exactly the signed business, but
attribution finds no relayer exec carrying the business, so the
operation stays `NONCE_CONSUMED_UNATTRIBUTED`, and the nonce walk finds a
gap and holds admission unresolved. Both fail closed, at the cost of
liveness: withdrawals and sweeps stay blocked until the execution is
understood. Comprehensive recovery is not claimed until this is
validated, by a funded check or the contract source.

## Live checks

`go test -tags live ./wallet/rhea -run Live -v` reads mainnet, the relayer
API, and 1Click without signing anything: the pinned templates and latest
MCA code hash, every view decoder, the captured transactions read back
through the archival fallback with identical extracted evidence, the
relayer configuration and history formats, and dry 1Click quotes for both
supply shapes (to an existing MCA with the supply message, and to the AM
with a register-and-supply message).

## Simnet

The simnet mock (`util/testing/one-click`, started by its `harness.sh`)
simulates the deployment `rhea.Simnet` beside its 1Click API: an account
manager, MCAs, Burrow, and two market tokens (USDC and USDT as
`usdc.test.near` and `usdt.test.near`), all inside the mock. A `--simnet`
wallet's lending engine reaches it through `RheaTest` (`wallet/app`): the
mock's NEAR JSON-RPC subset at `/rhea/rpc` and its relayer API at
`/rhea/relayer`. Supplies are 1Click payouts from a harness chain into
the RHEA world; withdrawals and sweeps leave through 1Click to a harness
chain.

The simulation follows what the engine relies on:

- the chain produces blocks; each block snapshots the state, so views at
  a named block and a final block lagging the head are served from
  history;
- an exec consumes its nonce in its own receipt, and every child receipt
  executes in a later block, so a transaction is incomplete until its
  last receipt runs and that block is final;
- each MCA re-encodes the business and recovers the EIP-191 signer,
  rejecting with `InvalidEvmSignature`, `WalletDoesNotExist`,
  `DeadlineExpired` (exec block time past the deadline), and
  `InvalidNonce`; the verification is written independently of
  `wallet/rhea`;
- receipts carry the mainnet event shapes (NEP-141 transfers, Burrow
  `deposit`, `withdraw_started`, `withdraw_succeeded`, `dip4`
  `ft_withdraw`, account manager fees) and `ft_resolve_transfer`
  results; delivery trees follow the captured mainnet deliveries;
- a business's transfer to a 1Click deposit address funds that swap, and
  a refund of a swap from NEAR is a verifier payout reported among the
  swap's NEAR transactions.

Fault injections (`RheaFaults`, set through `/test/rhea/faults` or the
harness's `rhea-faults` helper):

| Fault | Effect |
| --- | --- |
| `lostResponses` | the relayer executes the next submissions but drops the reply |
| `execDelay` | exec inclusion waits; past the deadline it fails `DeadlineExpired` |
| `holdReceipts` | child receipts wait while the exec has consumed its nonce |
| `receiptDelayBlocks` | blocks added before every child receipt |
| `finalLag` | the final block lags the head (stale finalized views) |
| `failWithdraws` | Burrow's `execute` Withdraw fails |
| `rejectBurrowDeposits` | Burrow refuses deposits, refunding into the MCA |
| `rejectForwards` | a new MCA returns the account manager's forward |

`/test/rhea/warp` advances chain time (the admission window),
`/test/rhea/nonce` sets an MCA's nonce (a business executed elsewhere),
and `/test/rhea/fund` credits a plain balance of unknown origin; the
1Click `/test/force` endpoint refunds, fails, or stalls a swap.

`TestRheaSimnetEndToEnd` (`wallet/core`) runs supply with account
creation, withdrawal, and both sweeps against the mock over HTTP through
the engine's production wiring; `TestRheaSimnetFaults` covers a lost
reply, a failed Withdraw, a refunded withdrawal leg swept back into
supply, an expired deadline, a stale nonce, held receipts, a delivery
refused by Burrow, a forward returned to the account manager, and an
engine restart mid-flight.

`TestRheaSimnetRestore` restores the identity into a clean database
against the same mock: with an exec's child receipts held past the
restored admission window under stale finalized views, withdrawals and
sweeps stay blocked until the receipts run and the nonce checkpoint
advances; and a completed refund in the MCA is discovered as a balance of
unknown origin and swept without the operation that caused it.

A business, delivery, or sweep that succeeds against the mock is not
evidence the deployed contracts accept it. The mock simplifies:

- storage: verifier and Burrow payouts register their recipients with the
  token automatically, ft_transfer_call to a recipient is not checked for
  registration, and storage deposits are not priced against storage used;
- attached deposits: the one-yoctoNEAR deposits NEP-141 and Burrow
  require are not checked, and gas is neither metered nor limited;
- Burrow: a withdrawal checks only the account's own supply, not the
  asset's available liquidity; shares equal balances; there is no
  interest, price oracle, collateral, or borrowing;
- the relayer accepts any well-formed request for a known MCA without
  checking its fee, and `exec` is not restricted to the relayer as caller;
- the account manager serves the pinned templates, so template changes are
  never simulated, and market parameters are fixed (six decimals, twelve
  extra decimals, 3 tokens per NEAR, 0.3 tokens creation fee);
- after a failed request the simulated MCA still runs the rest of the
  business (the real behavior is U2);
- the world is in memory and does not survive a mock restart; `on_auth`
  is not simulated.

## Unverified behavior

| Item | Status | Handling |
| --- | --- | --- |
| U1 relayer fee acceptance | Fee formula mirrors the SDK; acceptance observed only through captured execs | Rejection resolves through `SUBMIT_UNKNOWN` |
| U2 failed `Withdraw` inside a business | Not observed | Per-step attribution; `EXEC_FAILED` with moved amounts recorded |
| U3 rejected recipient message or failed AM forward | Not observed | `DELIVERY_UNRESOLVED` until refund destinations are known |
| U4 `exec` from a caller other than the relayer | `InvalidCaller` exists; other entry points unexamined (see the recovery limitation) | Unattributed executions stay active; admission unresolved |
| U5 nonce and deadline semantics | `InvalidNonce` and `DeadlineExpired` exist in the code | `NOT_EXECUTED` flagged unconfirmed |
| NEAR-origin refund shape | Assumed `dip4` `ft_withdraw` to the refund address | Unattributed refunds stay `REFUNDED` |
| Token-denominated `GasPayment` | Observed only in `wrap.near` and `lst.rhealab.near` on early accounts | Sweeps use native NEAR |

The release-gate procedure covers U5 and the refund shape, observes U1
once, and leaves U2 through U4 to optional checks or later validation;
its coverage table states which step covers what.
