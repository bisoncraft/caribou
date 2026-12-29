# RHEA lending backend

Design of Caribou's backend for supplying to and withdrawing from RHEA
(Burrow) lending markets through RHEA's cross-chain multichain account
(MCA) route. Background and market research are in
`rhea-lending-research.md`; the funded release-gate procedure is in
[rhea-lending-release-test.md](rhea-lending-release-test.md).

Scope: supply, position display, withdrawal, and sweeps of an MCA's plain
token balance, from the `wallet/appserver` handlers down to a protocol
package, with the interest record and the summary the screens are drawn
from. The screens themselves (`wallet/appserver/desktop`, `mobile`, and the
`shared` code both use) are not described here. No borrowing, and supplied
funds are never designated as collateral. Mainnet, plus a simulated
deployment for simnet (see Simnet).

## Deployment

| Role | Account | Notes |
| --- | --- | --- |
| Account manager (AM) | `multica.near` | v0.3.4; creates MCAs and holds the identity registry |
| MCA | `rheaNNNNNN.multica.near` | global contract code `9ccDF9P8…` (v0.1.7), the account manager's latest as of 2026-12-16; earlier accounts were moved to it from `FDX6nYTm…` (v0.1.6), and some still run older code (see Account code) |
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
| `wallet/rhea` | Protocol layer: identity, canonical business encoding, builders and validator, recipient messages, typed views at named blocks, receipt-tree decoding and extractors, relayer client, the data service's pool history client (`rates.go`) |
| `wallet/asset/eth/evmkey` | EVM key derivation shared with the EVM wallets |
| `wallet/asset/near/nearrpc` | `ViewClient`: views at a block, final block, `EXPERIMENTAL_tx_status` and block headers by hash with archival fallback, cross-endpoint corroboration, and block headers and views read on the archival endpoints only (`ArchivalBlockByHeight`, `ArchivalCallFunction`). The package registers no asset, so core's import of it does not register NEAR or `usdc.near` |
| `wallet/intents` | 1Click client; `CustomRecipientMsg` and `NoAppFee` quote fields |
| `wallet/db` | `RheaOp` and `RheaAccount` records; the interest record's readings, counting periods and lookup flag (`rhea-interest.go`); daily pool rows for the rates (`RheaPoolDay`) |
| `wallet/core` | Engine (`rhea.go`), supply (`rhea-supply.go`), withdrawal (`rhea-withdraw.go`), sweep (`rhea-sweep.go`), approvals (`rhea-approval.go`), the 1Click leg rules shared with swaps (`intents-leg.go`), pool flows and readings (`rhea-interest.go`, `rhea-reading.go`), the summary (`rhea-summary.go`), display fields (`rhea-display.go`), and the display rates (`rhea-rates.go`) |
| `wallet/appserver` | HTTP handlers (`rhea.go`) |

### HTTP API

All routes are under the authenticated API group.

| Route | Purpose |
| --- | --- |
| `GET /rhea/markets` | Market parameters and rates; a market whose state cannot be read carries the reason as `unavailable` (see USD rates for how it differs from `supplyUnavailable`) |
| `GET /rhea/rates` | The dollar markets' current rates and their history, for display only (see Rates) |
| `GET /rhea/account` | Discovery status, positions, plain balances, the MCA's unlocked NEAR (`unlockedNEAR`), admission state; with no account, each market's creation fee. A position whose market or balance cannot be read carries the reason as `unavailable`, with its token amounts empty, never zero |
| `GET /rhea/ops` | Every lending operation, newest first, with `retryAt`, `needsAttention`, `canDismiss`, `returnedTo` and the display fields computed when read |
| `GET /rhea/portfolio` | The wallet balance records available, paired with the lending summary, from local records without a network request (see Summary) |
| `POST /rhea/ops/dismiss` | Dismiss an unresolved operation whose evidence is final (see Dismissal) |
| `POST /rhea/ops/override` | Accept an acknowledged policy override for an operation whose evidence has not arrived (see Overrides) |
| `POST /rhea/supply/preview`, `/execute` | Supply from a wallet asset, creating the MCA when needed |
| `POST /rhea/withdraw/preview`, `/execute` | Withdraw supplied tokens to a wallet asset |
| `POST /rhea/withdraw/result` | What an attributed withdrawal took from the account (see Summary) |
| `POST /rhea/sweep/preview`, `/execute` | Move an MCA plain balance into supply or to a wallet asset |

Every signature for the lending account requires the app password, taken
from the request or the cached session password. A supply to an existing
account needs it only when sends do.

A `rheasummary` notification (`TopicRheaSummaryUpdate`) is a signal to
read the summary again through `/rhea/portfolio`, and carries no figures.
It is sent after a reading, an operation, a period or the lookup flag was
stored, with the latest revision when that revision is newer than the
last one sent, so several stores can pass before one notification. A
market that accepts deposits again sends it without a revision.

### Approvals and execute answers

Each preview carries an approval, `previewID`: a random ID Core makes and
keeps in memory with the exact inputs, amounts and bounds the preview
showed (`core/rhea-approval.go`). An execute request is only
`{previewID, pass}`, so no figure but the shown ones can be executed: the
supply's source amount, minimum delivery, account state, creation fee and
network fee; the withdrawal's gross amount (net plus the relayer fee),
minimum output and fee; the sweep's exact amount, minimum output and fee.
Execute re-plans and refuses a fresh quote or fee past those bounds.

An approval can start something once, within 60 seconds of its preview, in
the process that made it, for the same login, and while no lending
operation has been stored since the preview listed the operations. The
preview lists every unfinished operation and those of its own direction
created in the last 24 hours, whatever their outcome (`ops`), and whether an
execute is being prepared (`preparing`). The list and the approval come
from one state of the operations, so an operation stored after the list
ends the approval. The directions are into the pool (a supply, a sweep
into supply) and to the wallet (a withdrawal, a sweep to a wallet); a
sweep to a wallet is the one with a 1Click leg. Listed operations, and the
operation an execute answer carries, have the display fields
`/api/rhea/ops` serves (see Display fields).

Every operation stores the `previewID` it was made under. An execute
request first looks the ID up among all stored operations, ended and
dismissed ones included, and answers with the operation it finds, also
after a restart or once the approval has ended. A failed lookup is an
error, never a miss. The password is read last: a stored operation, an
answer already given, the wait for the same `previewID` and the refusal
of an unknown or ended approval all come without it, so a repeated
request without a password gets its final answer within the approval's
60 seconds. The lookup is repeated in the locked step that stores the
operation, and a hit there returns before any deposit is sent or any
request is given to the relayer.

One execute is prepared at a time. A request with the `previewID` being
prepared waits for it and gets its answer; a request with another one is
refused as busy.

Every request gets one of three answers:

- **An operation**: it was stored, whatever failed after it (a supply's
  deposit send that then failed is recorded on its leg as `sendError`).
- **A refusal**, marked `"refused": true` with a code of `core.Error`:
  the approval is used up, started nothing and never will. The answer is
  kept for the life of the process, so asking again gets the same
  refusal. The codes are in the table below. Previews, a supply's
  included, refuse with the same codes and figures as a plain API error
  with `code`, not marked `refused`, and a preview's error uses up
  nothing. A first supply below the creation minimum is the exception: its
  preview succeeds, with `belowCreationMinimum`, `creationMinimum` and a
  `previewID`. The approval keeps the floor, not the flag, and execute
  plans again, so the execute is refused with code 41 if the fresh plan
  still falls short of the minimum, and can go through if a fresh quote
  clears it with the other checks passing.
- **Any other error of the API**, a wrong password, a lost session or a
  failed lookup included: this call stored and sent nothing, and the
  approval is left as it was. No deposit was sent and nothing given to the
  relayer, though a local signature, a quote or an account record may
  exist. A wrong password carries `RheaWrongPasswordCode`, which is not a
  refusal.

| Code | Name | Meaning |
| --- | --- | --- |
| 40 | `RheaPreviewAgainCode` | A fresh quote, fee, balance or account state moved past the approved bounds, or the approval is unknown or ended |
| 41 | `RheaAmountTooSmallCode` | A first supply below the creation minimum, an amount below the swap service's minimum, or a withdrawal or sweep below its least amount |
| 42 | `RheaBusyCode` | Another execute being prepared, a creation supply still under way, or a withdrawal or sweep that may still be admitted |
| 43 | `RheaWrongPasswordCode` | The password is wrong; not a refusal, and the approval stands |
| 44 | `RheaNotAdmittedCode` | The admission gate is closed |
| 45 | `RheaFundNEARCode` | The MCA has too little NEAR |
| 46 | `RheaUnavailableCode` | Another reason a withdrawal or sweep isn't possible now, or a pool that isn't taking a supply (`poolClosed`, `poolFull`) |

Tests in `core` pin the values, and the client (`shared/src/transfer.ts`)
names the same numbers.

A refusal of a withdrawal, sweep or supply carries its figures in `details`
(`core.RheaErrorDetails`):

| Code | `details` |
| --- | --- |
| `RheaBusyCode`, `RheaNotAdmittedCode` | `admission`: the gate's codes (`pending` for busy) |
| `RheaAmountTooSmallCode` | `leastAmount` and `leastBy` |
| `RheaUnavailableCode` | `reason`: `feeCap`, `noRoute`, `supplyArriving`, `poolClosed`, `poolFull` (a sweep into supply or a supply beyond the supply limit), `quoteUnusable` (a payout quote whose least delivery isn't above zero and at most its expected delivery), or `leastAboveBalance` and `leastAbovePool` with `leastAmount`, `maxAmount` and `leastBy` |
| `RheaFundNEARCode` | `nearMissing` (yoctoNEAR, exact) and `account` (the MCA) |

The least amount is the largest of 50 times the relayer fee, one base unit
and the swap service's minimum when a quote reported it; a withdrawal's
amounts leave the lent balance, so its fee is added. When the least amount
is more than can be taken out now (`maxAmount`, on the same terms), every
amount is refused with `leastAboveBalance` or `leastAbovePool`, whichever
limits it, since asking for more can't help. `leastBy` names what set the
least amount: `fee` for 50 times the fee, `swap` for the swap service's
minimum, and nothing for one base unit. A payout quote is checked as usable
before a preview asks for NEAR and before an approval is issued. A preview checks in this
order: the fee cap, the least amount, the balance, the pool, the route,
then the MCA's NEAR, so an amount that can't move is never answered with a
request for NEAR. An execute checks the NEAR before it asks for the binding
quote. The account view, withdrawals and sweeps build the admission input
the same way, so the installation's own last business reads as
`verifying`.

A call without a usable answer (a lost connection, an HTTP error, no
answer in time, or a body of another shape) may have been carried out.
An answer counts only if its shape fits: an operation with the same
`previewID`, a marked refusal, or `ok: false` with a message. From then
on the client only settles the call: it sends execute with
`"settle": true` and the same `previewID`, until an operation or a
refusal comes back; an error of the API in between doesn't end this.
Settling never starts anything and needs no password
(`core.RheaSettle`). It goes through the same lookup and gate as
execute, and answers the stored operation or the answer already given,
waits for a call being prepared, and otherwise ends the approval with a
final `RheaPreviewAgainCode` refusal, which a call that arrives later
also gets. The stored operations are read again under the gate before it
refuses, and after each wait: a call that broke off between the store and
its return (a panic in a wallet call) leaves an operation and no answer,
and a stored operation is the answer even while its deposit is being
sent. An execute call reads them again under the gate in the same way
before it records any refusal, so a call that waited on one that broke off
after storing gets the operation, not a refusal for the stored operation's
move of the sequence. A failed read is an error, never a refusal, and
leaves the transfer open. If every call made with a `previewID` was
answered with an error of the API, nothing is open.

The same codes reach previews: a supply preview below the swap service's
minimum carries `RheaAmountTooSmallCode` and names the minimum in the
source coin, and one made while a creation supply is under way carries
`RheaBusyCode`.

Previews also carry figures for the check step: the quote's dollar values
on both sides (`amountInUSD`, `amountOutUSD`), Caribou's part of the swap
from the quote's entry for Caribou's fee recipient alone (`caribouFee`,
absent when the quote has none, as for withdrawals and sweeps, which
carry no application fee), a sweep's NEAR fee in dollars (`feeUSD`), and
for a supply the wallet's own estimate of the deposit's network fee
(`networkFee`, in the atoms of the asset that pays it, including a new
token account on Solana). A withdrawal preview whose gross amount had to
be lowered to what can be withdrawn now says so (`lowered`), and what limited
it (`loweredBy`: `balance` or `pool`). Numbers above
2^53 − 1 are refused, so no amount loses precision in JavaScript.

### Display fields

Core works out four fields for every operation it serves for display
(`stampDisplay`, `core/rhea-display.go`): in `/rhea/ops`, in a preview's
`ops` and in an execute answer. They are never stored, so a change in how
they are worked out applies to old records too. `/rhea/ops` also stamps
`needsAttention`, `canDismiss`, `returnedTo` and `retryAt`; a preview's
`ops` and an execute answer carry the four display fields only.

| Field | Value |
| --- | --- |
| `outcome` | `active` while under way; then `done` (supplied in full, or a payout delivered), `partial` (part supplied, the rest left in the MCA), `stranded` (arrived in the MCA and not supplied), `unconfirmed` (a supply that ended with no deposit transaction recorded or reported, whose deposit may have been sent), `failed`, or `dismissed` |
| `direction` | `intoPool` for a supply or a sweep into supply, `toWallet` for a withdrawal or a sweep to a wallet |
| `walletAtoms` | The leg's wallet-side amount in the wallet asset's atoms, rounded down: what a supply sent, or what a payout delivered once 1Click reports it |
| `interestToken` | A withdrawal's recorded interest, in token base units (see Interest record) |

`walletAtoms` is converted from 1Click's units with the decimals 1Click
gave for the wallet asset when the operation was created
(`ServiceDecimals`), which can be more than the asset's own. Without them,
or without the asset's units, it is empty: a scale is never guessed.
`interestToken` is empty until the withdrawal's split is recorded, and
without the market's extra decimals stored at signing.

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
(amount and USD value), and a quote below it is flagged
(`belowCreationMinimum`) rather than refused, so the minimum can be shown.
Execute re-checks the minimum against the committed quote at the current
rate before anything is persisted or sent, and refuses with
`RheaAmountTooSmallCode`.

Execute refuses a committed quote whose input is not exactly the
approved amount. Before the supply is stored, the wallet estimates the
fee for the exact deposit, at the fee rate the send then uses: the wallet
must accept the deposit address, the source balance must cover the
amount, the asset that pays the fee (the parent chain's for a token) must
cover the fee by itself, and a fee more than a quarter and more than $0.10
above the one shown (or by an unknown dollar amount) is refused with
`RheaPreviewAgainCode`. A preview that showed no fee estimate can't be
executed and is refused the same way. The preview's stand-in address
isn't checked.

A wallet whose fee coin can't pay the fee fails its estimate. On the EVM
networks the preview then asks again without an address, which skips the
balance checks and gives the whole cost, and shows that fee with
`feeShort` set when the fee coin doesn't cover it. Elsewhere the estimate
without an address isn't used: Solana's leaves out the rent of a new
token account and its balance checks still apply, and XRP tokens and NEAR
check the balance either way. There the preview has no fee, as does one
whose fee coin balance can't be read, and the client says the fee couldn't
be estimated. Execute refuses with `RheaPreviewAgainCode` a deposit whose
fee coin falls short on an EVM network, and any deposit whose estimate for
the real address fails elsewhere, so that a new preview shows what is
known.

The supply is stored before its deposit is sent, so one stored without a
deposit transaction may have been sent. Its quote's expiry is inferred,
not final (`EXPIRED`, inferred from `QUOTED`): the supply stays among the
followed operations, and a later service status supersedes it, until the
inferred-state horizon passes. The status is read before the supply is
given up, so one that spent the horizon offline gets one more look after a
restart. A supply never reported ends `EXPIRED` with `unconfirmed` set
and the outcome `unconfirmed`: it couldn't be confirmed, which is not
proof that nothing was sent. While it is followed, its note says it is
being checked ("Checking on supply"), and its end is announced as
"Supply couldn't be confirmed". The deposit is never sent a second
time. Cross-chain swaps share the leg code
and keep their own expiry rule.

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
NEAR, and a withdrawal is refused with `RheaFundNEARCode`, the NEAR
missing and the MCA to fund, when that balance is below the deposits plus
3 yoctoNEAR of `ft_transfer` deposits.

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
refusal (`RheaFundNEARCode`) names the MCA and the NEAR missing. MCAs are created with about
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
time and a note (`dismissal`). Like any operation no longer open, it is
stamped with the time it was first stored as ended (`endedAt`, set by
`storeOp`). The note, also sent as the notification, says "Dismissing
moved no funds", repeats the operation's last notes (where its tokens
went, or that they came back) and, for an unattributed refund or a
creation supply's binding, says what that means. Dismissing a dismissed
operation returns it unchanged. The answer is the stored record, without
the fields worked out at read time (`outcome`, `direction`,
`walletAtoms`, `interestToken`, `needsAttention`, `canDismiss`,
`returnedTo`, `retryAt`); a client reads `/rhea/ops` again for them. The final check
and the write happen under the operation lock. Every update through
`updateOp` (the polls and the attribution passes) skips a dismissed
operation, and an override is refused for one, so a poll that read the
operation before the dismissal cannot overwrite it, attribute it, or
make it active again. One write still lands: the summary can mark a
dismissed supply's source balance as read (`sourceBalanceRead`, by
`markSourceBalanceRead`), which changes nothing else. Backoff and
resubmission schedules are cleared under the same lock, and a pass that
finishes afterward reloads the operation and schedules nothing for it.
The same holds after any move to a state whose pass reads no attribution
backoff (a 1Click leg in flight, for one): backoff is scheduled and
shown (`retryAt`) only for a supply being attributed, a withdrawal or
sweep resolving its submission, a sweep in `EXECUTED`, and a leg in
`REFUNDED`.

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

`canDismiss` in `GET /rhea/ops` marks an operation that `dismissible`
has no objection to: `DELIVERY_UNRESOLVED`, `EXECUTED`, or a withdrawal
or sweep leg in `REFUNDED`, not dismissed, with final evidence, and for
a creation supply a no-account proof or an MCA named by its delivery. It
offers an attempt, not a result: a creation supply's binding is read at
the call, and a binding that is missing or names another account refuses
it. `NONCE_CONSUMED_UNATTRIBUTED` never rests on final evidence and is
never marked. Like `needsAttention`, it needs no network read, is
computed when read, and is never stored.

`returnedTo` in `GET /rhea/ops` reports a supply's recorded return to an
account that isn't the person's: `party` (`accountManager` or
`verifier`), `account` and `amount` in token base units. It is set only
for a supply with final evidence whose `refunds` hold an entry for the
operation's account manager or for the intents verifier, matched by
name, and only while the supply is unresolved or once it was dismissed.
A change to 1Click's lists clears `evidenceFinal` and can leave
`refunds` from the old lists, and a verifier return can still be followed
by a 1Click refund, so `refunds` alone is not read for display. The field
reports the recorded hop, not who holds the money now. It is computed
when read and never stored.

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
for an eligible operation without it the error names the financial risk.
Whether an override is due (`overrideDue`, the timing conditions) is
checked only after a correct acknowledgement, so the time an override
falls due is not learned without sending it. Like a dismissal's, the
answer is the stored record without the fields worked out at read time.
The conditions that need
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
   history and read on chain, whose transaction is final and complete,
   or lies below the gap assumption (see below); the verified prefix
   advances and is persisted;
4. for a sweep, no supply of the same token is `DELIVERED` or
   `DELIVERY_UNRESOLVED` (a pending delivery can still change the
   balance).

A gap in the nonce chain (a nonce the walk cannot verify: a request the
relayer history does not list, from another installation or from before
a restore, or a nonce consumed outside the relayer) leaves admission
unresolved until the gap assumption is taken. Within the first-sight
window the window alone is given as the reason (`window`); after it, the
reason is the gap (`gap`). When every unverified nonce belongs to a local
operation, the reason names those operations as the last ones awaiting
verification instead (`verifying`). Once a local operation's exec at the checkpoint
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

A walk that leaves admission unresolved is not repeated at every refresh:
the next one waits 30 seconds, doubling to two hours, and the delay
starts over when the account's nonce or checkpoint moves. The account
view's last walk carries the time of the next one (`retryAt`). The delay
is kept in memory, so a restart walks at once.

### Gap assumption

The relayer history lists only the requests RHEA's site submits with
display data (`page_display_data`); on mainnet it lists none of
Caribou's, so a restored wallet cannot find the execs of its earlier
requests, and one installation cannot find those of another on the same
seed. Such nonces are taken as complete once the account's requests have
stopped for the signature window. A restore and a second installation's
request are handled alike.

A gap is seen when a refresh reads the MCA's nonce at a final block above
the checkpoint, the walk has not verified the nonces in between, and no
local operation on the MCA is `SIGNED`, `SUBMITTED` or `SUBMIT_UNKNOWN`
(condition 1). The account record keeps it as `GapSince`: the nonce, and
the height and chain time of that refresh's final block, stored in UTC.
Before the assumption is stored, the record is read again under the
account lock and must still hold the same gap: the same nonce and height,
and the same instant, compared as an instant, since a record stored with
another offset decodes to a zone of its own each time. A restore sees
one at first sight. A later refresh that reads a different nonce moves
`GapSince` to its own block, which restarts the wait; one whose walk
verifies the gap clears it. While a local operation may still be
admitted, no gap is recorded, and a recorded one is kept as it is.

When a refresh's final block is at or past `GapSince` chain time plus
`rhea.MaxDeadlineWindow` plus the two-minute margin (twelve minutes), the
nonce read there still equals `GapSince`'s, and no local operation may
still be admitted, the nonce becomes the checkpoint. The account record
keeps the assumption apart from what was verified: `AssumedBelow` is that
nonce and `AssumedHeight` that block, the account view shows them as
`assumed`, and `GapSince` is cleared. The assumption is logged at info
level. A gap seen later is assumed in turn.

The assumption rests on two premises that the held nonce does not prove.
The first is that no signature this installation did not make, signed
before the nonce last moved, can still be admitted. Caribou's own
validator (`wallet/rhea/business.go`) refuses a deadline more than ten
minutes past the block it checks against; the wait takes the same bound
to hold for every other client, which nothing read here establishes. The
second is that every assumed nonce's business has finished: it was
consumed at least the wait before the block the assumption is taken at,
and its receipts, child receipts included, are taken to have run by then.
A delayed receipt is not proven complete by a nonce that holds still.
Only the refresh's own final block is read: a wallet that stays closed past the
wait takes the assumption at its next refresh, and no nonce is read at
an older block, which the regular endpoints may no longer keep. A nonce
that moved while the wallet was closed is a new gap, and waits from the
refresh that reads it. Below the assumed nonce the walk verifies nothing
and records no foreign exec; above it, the walk still runs with its
back-off, so this installation's own requests verify by their batch
results and an exec the history does list is still recorded.

An installation that keeps making requests at intervals shorter than the
wait keeps restarting the other's wait; the other's take-outs stay held
until the requests stop for twelve minutes. A take-out of this
installation whose reply was lost (`NONCE_CONSUMED_UNATTRIBUTED`) leaves
a gap too: it is assumed after the wait, and the operation keeps its
state.

## Fees

| Business | Fee | Caps |
| --- | --- | --- |
| Withdrawal | relayer `GAS_FEE` for the token plus 0.00125 NEAR per storage deposit, valued at the NEAR price over the token's price (both ticker rates, or both fresh 1Click prices without them), paid from supply | 2 % of the net amount (a least amount of 51 × fee leaving the lent balance) and 2 USD at the same token price |
| Sweep | `GAS_FEE` for `near` plus 0.00125 NEAR per storage deposit, as a native NEAR `GasPayment` | 2 % of the swept amount (fee valued at `get_near_value`) and 2 USD at the NEAR ticker rate, or the fresh 1Click wNEAR price without one |

Fees round up and net amounts round down in integer arithmetic. The USD
cap converts at the exact value of its price and rounds down, so the cap
is never worth more than 2 USD at that price.

A withdrawal's NEAR part is priced as RHEA's site and SDK price it
(`searchMatchAssetId` in the SDK, 0.1.22): `GAS_FEE` plus the storage
deposits × 0.00125 NEAR × the market NEAR price ÷ the token's price. A
withdrawal made through the site paid 5710 USDC base units with
`GAS_FEE` 3000, one deposit and NEAR at 2.168 USD; `get_near_value`
(3.00) would have charged 6750. For the wNEAR market the NEAR part is
exactly the NEAR. Because the fee moves with the prices, an execute whose
fee has risen by up to 5 % of the NEAR part over the previewed fee signs
the previewed fee; a larger rise is refused, and the preview is run
again. The signed fee is never more than the one previewed. The caps guard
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
A restored wallet sees its earlier requests as a gap at first sight and
takes the gap assumption once the nonce has held still for the window
(see Gap assumption). Its balance shows from its first reading, during
the window too, with interest unknown; interest is counted from its
first settled reading, which comes after the assumption: interest earned
before the restore is not shown, and the account view says so (`found`
on the market).

Two installations of the same seed both work. Each takes the other's
requests as a gap: its take-outs and sweeps are held, with the reason
`gap`, until the account's requests have stopped for twelve minutes, and
its balance keeps showing meanwhile. Its readings do not settle during
the wait; once the gap is assumed, the assumption ends the counting
period at the last settled reading before it and starts a new one at the
first after it, so interest counted before is kept and the interest of
the gap interval is lost. The creation guard is local, so two installations that both see no
account can both send a creation supply. The account manager binds the
identity on the first delivery that lands and refuses the second
(`Already bound`); the second delivery's tokens are credited back to the
intents account that withdrew them, not the origin wallet (see Supply),
and no refund to the origin wallet is established.

## Account code

The MCA code is a NEP-591 global contract the account manager names by
hash (`get_latest_mca_wasm_code_hash`); the account view reports an
account's own hash (`codeHash`) beside the latest (`latestCodeHash`).
Nothing in Caribou depends on the hash. On 2026-12-16 the latest was
`9ccDF9P8DoSbvHHLcKH3ja6j62yQboyoFH1cVfSA8j8C`, whose NEP-330 metadata
reads version 0.1.7, built from `ref-finance/multichain-account` at
`0ecfe9c15c5a`; the relayer configuration advertised `MCA_VERSION` 0.1.7.
`rhea001569`, whose captured execs ran under 0.1.6
(`FDX6nYTmwVVwkjSXwFZ8xRjkPsyU1BEt1QqB9TbXwD11`, built from `e38610b6e4ed`),
ran 0.1.7, and `rhea000001` still ran 0.1.5: accounts move to new code one
by one (both versions export `upgrade_to_latest`). The repository is not
public, so the comparison below rests on the two deployed wasm files and
on one 0.1.7 exec.

What the binaries contain (exports and embedded strings; behavior is
inferred, not run):

- Both versions export the same 23 methods, and both contain the five
  refusal names checked in this comparison (`InvalidNonce`,
  `DeadlineExpired`, `InvalidEvmSignature`, `InvalidCaller`,
  `WalletDoesNotExist`). 0.1.7 adds others, among them the decoding
  errors `invalid zlib data` and `invalid decompressed JSON`.
- 0.1.7 contains a `public_authorization_accepted` event of standard
  `mca` with `auth_source`, `authorization_id`, `business_hash`,
  `signer_wallet_hash` and `tx_request_count`, domain tags
  `MCA_AUTHORIZATION_V1`, `MCA_BUSINESS_V1` and `MCA_WALLET_V1`, and
  authorization source names `exec_wallet_signature`,
  `exec_near_predecessor`, `on_auth_wallet_signature`,
  `intents_wallet_signature` and `zcash_transaction_verifier`.
- 0.1.7 contains zlib and base64 decoding and the error `Invalid
  ft_on_transfer message: JSON: ; compressed:`, which suggests that
  compressed `ft_on_transfer` messages are tried beside plain JSON.
  Plain JSON supply messages, which Caribou sends, are expected to be
  accepted; the funded release test confirms it.

What was observed, on one path only (a third party's relayer `exec` of a
withdrawal):

- The MCA's own receipt logged one `public_authorization_accepted`
  event (version `1.0.0`) with `auth_source` `exec_wallet_signature`,
  `mca_id`, `nonce` and `deadline` beside the fields above. Whether every
  authorization path logs it is not shown by one exec. The receipt
  decoders select events by standard, so it is skipped.

The exec, `6PRhH1uBmvw57a7vkwwZDcNLpQURLHaDdKcWQLUsjZvf` on
`rhea001569` (a withdrawal with collateral, nonce 120), read back through
`wallet/rhea` as a complete tree with its evidence available. Its
transfers, Burrow events and exec call decoded, and its business,
re-encoded canonically, recovered the signing identity strictly and in
the re-emitted encodings. Its transfers are three plain `ft_transfer`
actions, with no `ft_transfer_call`: `ResolvedTransfers` succeeded with
none present, and the capture holds no 0.1.7 transfer resolution. The
events it shares with the 0.1.6 captures in `wallet/rhea/testdata`
(`ft_transfer`, `withdraw_started`, `withdraw_succeeded`, `fee_detail`)
have the same keys; `decrease_collateral` appears only in this capture,
with no earlier one to compare. Caribou's own business shapes, a supply
delivered with the recipient message, transfer resolution and the refusal
paths under 0.1.7 are left to the funded release test.

## Recovery limitation: execution outside the relayer

Recovery and attribution follow only `exec` transactions submitted by the
relayer. The deployed MCA code (v0.1.7; the source is private) also
exports `on_auth`, the hook `intents.near` calls for an `auth_call`
intent, and `execute_zcash_business`, and its identifiers include a
business-with-signature message type. Version 0.1.7 names its
authorization sources in the `public_authorization_accepted` event (see
Account code): `exec_wallet_signature`, `exec_near_predecessor`,
`on_auth_wallet_signature`, `intents_wallet_signature` and
`zcash_transaction_verifier`. Paths other than a relayer `exec` therefore
exist in the code. Whether any of them accepts a business for an EVM
identity is not established from the code alone, and no execution through
them has been observed on the accounts sampled.

If a business can run through such an entry point, it consumes a nonce in
a transaction that is not a relayer `exec`, which the walk cannot verify.
Such a nonce is a gap like any other, and is taken as complete once the
nonce has held still for the wait (see Gap assumption). Signed requests
are public once submitted (the relayer's batch endpoint returns them without
authentication). Such an execution runs exactly the signed business, but
attribution finds no relayer exec carrying the business, so the
operation stays `NONCE_CONSUMED_UNATTRIBUTED`, and open: its position's
readings do not settle and its interest stays unknown until the
execution is understood. The nonce walk finds a gap, which holds
withdrawals and sweeps only until the gap is assumed (see Gap
assumption). Comprehensive recovery is not claimed until this is
validated, by a funded check or the contract source.

## Interest record

Interest is measured, not taken from rates. Each position (account
manager, MCA and token) is read at final blocks, and the record keeps the
latest reading, the latest settled one, and the position's counting
periods (`db.RheaReading`, one record per position). A reading
(`db.RheaReadingPoint`) holds, from one block, the supplied balance and
shares, collateral, debt, the MCA's own token balance, the market's pool
balance and shares, any assets outside the allowlist, and the foreign
nonce: one above the highest nonce among the execs the nonce walk
recorded on the account (`RheaAccount.ForeignExecs`), those whose business
one of this wallet's identities signed but no local operation matches.

A reading is attempted at every engine refresh (every 5 minutes while
logged in, once lending has been used, and when the engine is asked to
look again) and before a supply to an existing account, a sweep into
supply and a withdrawal, at the block the operation is planned at. The
attempt is not required: a refresh whose discovery, block or nonce read
fails takes no reading, and a failed reading (`takeReadings`) records
the error, stores no point, or stores one that is not settled. Its
callers go on either way, so a withdrawal can split against an older
settled reading, and the summary shows the last reading stored. A reading
is settled when the account's nonce checkpoint equals its nonce, no operation
on the position is open, and its block is at or above every receipt
recorded for the account. Only settled readings move the periods.

### Pool flows

Every operation carries its pool flows (`RheaOp.PoolFlows`): the Burrow
`deposit` and `withdraw_succeeded` events for its MCA and token, the
relayer fee's withdrawal included, each at the height of its receipt's
block. They are read from the same final, fully reported receipt subtree
as the operation's ledger events, in the same update that attributes the
phase, and keyed by receipt, log and item so evidence seen twice counts
once. `PoolFlowsKnown` is set once every phase that can move the
operation's money into or out of the pool is attributed, or the operation
is proven never to have reached the pool. The flows are also known
(`opFlowsKnown`) without it for a supply proven never funded, a sweep to a
wallet (it moves only the account's own balance), and any operation in
`NOT_EXECUTED`, which a superseded withdrawal reaches without the flag.
Otherwise the flows are unknown, not none: requested amounts, fees and
`DrawnFromAccount` are never used as flows.

Open, for settledness, is a separate rule (`opOpen`): a supply is open
while it is active and its flows are not known; a signed business is open
in `SIGNED`, `SUBMITTED`, `SUBMIT_UNKNOWN`, `NONCE_CONSUMED_UNATTRIBUTED`
and `EXECUTED`, until its exec is attributed, whatever its 1Click leg is
doing; a dismissed operation is never open.

### Counting periods

Interest in a period at a settled reading is

```text
balance at the reading - start balance + releases - deposits
```

over the flows above the period's start and at or below the reading, so
money moved by recorded operations cancels and what is left is what the
balance grew by itself. All amounts are Burrow internal units; interest
can be negative when the share price falls.

A period starts:

- at the creation supply's starting reading (`first_deposit`), stored with
  the supply: zero shares and the market's pool at the final block that
  showed the MCA not to exist, when the share check covers everything from
  there to the first settled reading;
- at the first settled reading otherwise (`found`), as after a seed
  restore or for an account opened elsewhere;
- at the reading after an ended period (`restarted`).

A gap assumption (see Gap assumption) ends a market's open period once:
at the first settled reading at or above `AssumedHeight` after one below
it, however late that reading comes and however well the shares match,
since the nonces taken as complete may have moved money in any way. The
creation supply's starting reading is not used when an assumption lies
between it and the first settled reading.

Between two settled readings the activity must match the recorded flows.
It doesn't when either reading shows collateral or debt, when the foreign
nonce changed, when a withdrawal with an unknown split released money
between them, or when the change in shares falls outside what the
recorded flows allow. The share check converts each flow at the lower and
the higher of the two readings' pool share prices, with exact integers
(a deposit adds `floor(D / hi)` to `floor(D / lo)` shares, a withdrawal
takes `ceil(W / hi)` to `ceil(W / lo)`), and with no flows the shares must
not move. When the activity doesn't match, the period ends at the previous
settled reading with the interest it had then (`FinalInterest`, empty when
it couldn't be worked out) and the reason (`EndReason`), and a new one
starts at this reading. No period is open while the position holds
collateral or debt. An ended period is never recomputed.

### Withdrawal split

A withdrawal's release is divided into interest and the money put in,
interest first (`RheaOp.Split`, `db.RheaInterestSplit`). It is an
allocation from what had been earned, not a measurement of the units
withdrawn. When the withdrawal is signed, the split records the current
period and the interest earned in it at the last settled reading. When its
release is attributed, interest is the smaller of what was released (the
relayer fee included) and what the period had earned at signing less the
interest other withdrawals of the period have recorded, never below zero;
the rest is principal. The split is set once, under the lock that stores
the operation, so the withdrawals of a period never split out more than it
earned in whatever order they are attributed. A last settled reading
below the account's `AssumedHeight` is no point to split at, since the
nonces taken as complete may have taken that interest out already: the
split is unknown until a settled reading above the assumption exists.
Without a settled reading or
an open period at signing, the split is unknown, not zero, and never
blocks the withdrawal; neither does a damaged record. A failed read of
the record at signing is an error, and the withdrawal is not signed.

## Summary

`GET /rhea/portfolio` (`core.RheaPortfolio`) returns the wallet balance
records that are available (a wallet without one is left out) with the
lending summary, read from local records without a network request: one
snapshot of the lending records at one revision first, then copies of the
balances. The two are successive reads, so a change between them can show
as a short discrepancy until the next read. `lending` is null when
lending has never been used, and `lendingError` says why the records
could not be read, so the lending part is then unknown rather than
unused. A total then shows the last complete one, or with none, the
wallet balances alone with a note: a summary read earlier is never added
to newer balances, which may already hold money it counts.

The summary carries the revision, the MCA, the restore lookup flag while a
lookup is pending, one entry per market, assets outside the allowlist,
`incomplete` (why the lending part of a total is incomplete), and
`checking` (the ended-supply check below, separate from the amounts'
statuses). Each market has five amounts, each with its reading's block
time and a status. They come from the newest reading, settled or not,
while no operation on the position is open: a reading's block state is
the balance whatever the nonce checkpoint says, so a gap never withholds
it, as during a restore's window. With an operation open they come from
the last settled reading, against which the money on its way is listed
apart (`transit`), so nothing counts twice; with none settled all five
are then `unknown`, and `incomplete` says so. "Has not been read" is
given only for a market with no reading at all. The status is `checking`
while an operation on the position is open; otherwise `old` when the
reading is 15 minutes old or more, its block time is further in the
future than the allowed clock skew, or a reading error was recorded after
it was read; otherwise `current`. Interest figures come from settled
readings only: amounts shown from a reading that isn't settled leave
them `unknown`, never zero.

- `lent` is the supplied balance less what withdrawals not yet covered by
  a settled reading take out; `unlent` the MCA's own token balance less
  what sweeps out take; each is shown no lower than zero. A withdrawal
  counts with its signed maximum and fee from signing until its
  movements are recorded, and one that ended with its movements unknown,
  as a dismissed one can, until a reading requested after it ended. One
  that ended with no `endedAt`, stored by a build that kept none, counts
  as ended before any reading. Once
  an operation's movements are recorded, only those above the reading are
  taken off: its pool releases from `lent`, and from `unlent` its
  transfers out of the account less the releases' proceeds paid into it.
  Burrow lowers the supplied balance at a release's `withdraw_started` and
  logs `withdraw_succeeded` in a later callback, so a release, the relayer
  fee's included, is placed at its start (`DebitHeight` on the pool flow,
  matched to the success by amount); the success height stays the
  evidence for the share check and interest. A transfer is placed at the
  receipt that logs it, where the balance changes, which covers a sweep
  out. A release with no single matching start, or recorded before start
  heights were kept, can't be placed against a reading below its
  success: such a reading isn't shown, the last settled reading is, with
  the movements above it, and with none the market's value is unknown and
  the total partial. A credit after the operation's last pool flow, such
  as a refund paid back into the account, is left for a later reading to
  show.
- `value` is the supplied balance plus the own balance less both
  deductions, clamped at zero only at the end: what the position adds to
  a total. It is unknown while the account holds collateral, debt or an
  asset outside the allowlist. Totals use `value`, never `lent` plus
  `unlent`.
- `collateral` and `debt` are shown as read.
- `interestAllPeriods` is the final interest of every ended period plus
  the current one's at the last settled reading; `interestThisPeriod` the
  current period's alone, earned since `interestSince`;
  `interestInBalance` the current period's less what withdrawals split out
  of it. `started` is when the first period began, given from the periods
  whether or not the interest figures are known. Both of the next two
  need a first period that began when the account was found (reason
  `found`), never `first_deposit`: `found` marks one that began with a
  positive supplied balance, unless a supply of this wallet created the
  account, so earlier interest isn't known; `startedUnlent` one that began
  with a supplied balance of zero.
- `transit` lists money on its way, kept out of the total. A supply has
  a row while it is active with flows unknown, and once its flows are
  known until the reading the amounts come from covers them; a dismissed supply, one
  proven never funded and one whose refund ended have none, even with
  flows missing. A withdrawal or sweep to a wallet has a row from signing
  while the operation is active and not `NOT_EXECUTED`, whatever the swap
  service reports: a payout `REFUNDED` but still awaiting attribution
  keeps its row. Amounts are a supply's in its wallet asset's atoms, or
  a payout's in whole coins of the market token; one stored without the
  decimals that scale it has no amount.

A supply's money leaves a wallet balance before the lending side shows
it. While the supply is open its amount is a transit row, kept out of the
sum on purpose until a settled reading shows the credit. Once it is no
longer open, the engine reads its source balance, with the wallet
reporting it was synced before and after, and marks the supply
(`SourceBalanceRead`) only once the new balance is in place. While an
ended supply is unmarked and its source wallet has a balance record in
the pair, `checking` is set, the supply's market is marked
`sourceUnread`, and the total shows the last complete one and gives no
shares, with the parts still shown. With no last complete total, the
total is what is known with a note, and leaves out the `sourceUnread`
markets' values, the side that may hold the same money. That covers one overlap, the old wallet
balance beside the new lent amount at the supply's end; it does not make
the total exact at every moment.

`POST /rhea/withdraw/result` with an operation ID reports what an
attributed withdrawal took from the account, in token base units:
`released` (the withdrawal and the relayer fee's own withdrawal), `fee`
once proven from receipts, `drawnFromUnlent` when the pool released less
than was sent, and `remaining`, the latest settled lent balance once a
settled reading covers the withdrawal, with its block time. `known` is
false, and the amounts empty, until the exec's pool flows are attributed.

## Rates

`GET /rhea/rates` serves, for USDC and USDT, the yearly rate lenders receive
now, the growth of the pool's balance per share over the last 30 and 365
days, and each of the last 12 calendar months. Rates are display figures:
nothing in them enters balances, the interest record or admission, and a
failure in them never blocks a supply or a withdrawal. `supply_apr` and
`borrow_apr` are decoded apart from the rest of a market, so a rate of the
wrong type only leaves the current rate out. Only the Cash and Earn views ask
for rates. Startup, the portfolio and the engine's refresh read none, and no
request carries a wallet address or account.

- The current rate is `expm1(supply_apr * ln(1 + borrow_apr) / borrow_apr)`
  from the quoted rates at a final block within `MaxClockSkew` of local time,
  left out with margin debt or a zero or invalid input. The last one read
  since the app started is served with the reason when the chain can't be
  read.
- The last 30 days are measured from the chain alone, and only they may be
  used for projections (`checked`). The start is the pool at an archival
  block 29 to 31 days before the final block, the end is the pool at the
  final block, and the time is the time between them. The block's height is
  guessed at 0.578 s a block, then, when that lands more than 12 hours from
  30 days, once more at the block time the first guess measured. One block
  serves both coins, with one view each. Each coin's start is kept in memory
  with its block's time, and a new one is read when it is no longer 29 to 31
  days before the final block. A failed read is tried again after an hour.
  Without a measured figure, RHEA's 30-day figure is served unchecked, with
  the reason.
- The history is RHEA's data service (`Deployment.HistoryAPI`), one row a
  day, stored one row per market and day: the year's figure and the months,
  always RHEA's figures. The first fetch asks for 400 rows, later ones for
  the days since the newest row with an overlap of three. An answer with a row
  later than now or two rows for one UTC day is refused before anything is
  stored. A stored row the service later reports differently is replaced. The
  service labels its times `+08:00`, but they are UTC. Redirects are refused.
- The newest row must be close to the chain, as a check for a broken
  service: the balance per share at the final block is not lower and has
  grown by no more than a yearly rate of 100% would add. Otherwise the
  history is refused with the reason.
- Windows from rows are measured by time, from the newest row back to the
  latest row at least 30 or 365 days before it. A start row further from its
  date than 5% of the window gives no figure. Months run from the first row
  of a month to the first of the next, which must fall in that next month.
  Growth can be negative and is served as it is. A price, growth, rate or
  amount that isn't finite gives no figure, and a missing figure has no
  numbers in the answer.

On 2026-12-16 the archival pool at block 225722910 matched the service's
rows within 1.5e-6 for all four markets, read as UTC; read as `+08:00`, the
differences were 6 to 700 times larger. The same day, the last 30 days
measured on chain were USDC 8.890% and USDT 6.764% a year, against RHEA's
8.873% and 6.866%.

## Live checks

`go test -tags live ./wallet/rhea -run Live -v` reads mainnet, the relayer
API, and 1Click without signing anything: the pinned templates and latest
MCA code hash, every view decoder, the captured transactions read back
through the archival fallback with identical extracted evidence, the
relayer configuration and history formats, and dry 1Click quotes for both
supply shapes (to an existing MCA with the supply message, and to the AM
with a register-and-supply message). `TestLivePoolHistory` compares one
archival pool per market, about 25 days back, with the data service's
rows; it spaces its requests, since public archival endpoints rate-limit.
`go test -tags live ./wallet/core -run TestLiveRheaRates -v` runs the rates
against mainnet and logs the 30 days measured on chain beside RHEA's.

## Simnet

The simnet mock (`util/testing/one-click`, started by its `harness.sh`)
simulates the deployment `rhea.Simnet` beside its 1Click API: an account
manager, MCAs, Burrow, and two market tokens (USDC and USDT as
`usdc.test.near` and `usdt.test.near`), all inside the mock. A `--simnet`
wallet's lending engine reaches it through `RheaTest` (`wallet/app`): the
mock's NEAR JSON-RPC subset at `/rhea/rpc`, which also serves archival
reads, its relayer API at `/rhea/relayer`, and its data service at
`/rhea/data`. Below its first block, at height 100,000,000, the mock's past
follows a fixed yearly rate per market (USDC 8%, USDT 6%), and both the
data service's rows and archival blocks follow it, so the last 30 days are
measured on chain. Simnet never reads mainnet. Supplies are 1Click payouts from a harness chain into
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
| `numericBorrowRate` | `get_asset` gives `borrow_apr` as a JSON number, as a changed contract might |
| `listAllRequests` | the relayer history lists every request submitted while it is set; without it, only those submitted with `page_display_data`, so none of Caribou's, as on mainnet |

`/test/rhea/warp` advances chain time (the admission window),
`/test/rhea/mode` sets Burrow's contract mode (such as `Maintenance`),
`/test/rhea/nonce` sets an MCA's nonce (a business executed elsewhere),
and `/test/rhea/fund` credits a plain balance of unknown origin; the
1Click `/test/force` endpoint refunds, fails, or stalls a swap.

A warp beyond `rhea.MaxClockSkew` (two minutes) leaves chain time ahead of
the wallet's clock, so a real wallet refuses every withdrawal and sweep
plan as a clock mismatch. A warp can't be undone, and a restart of the
mock loses its in-memory world, so a run with a real wallet waits the
admission window out instead; the tests set the engine's clock to the
world's chain time.

`TestRheaSimnetEndToEnd` (`wallet/core`) runs supply with account
creation, withdrawal, and both sweeps against the mock over HTTP through
the engine's production wiring; `TestRheaSimnetFaults` covers a lost
reply, a failed Withdraw, a refunded withdrawal leg swept back into
supply, an expired deadline, a stale nonce, held receipts, a delivery
refused by Burrow, a forward returned to the account manager, and an
engine restart mid-flight.

`TestRheaSimnetRestore` restores the identity into a clean database
against the same mock: withdrawals stay refused for the window, after
which the earlier nonce is assumed, the reading settles, interest counts
from it, and a withdrawal executes, with the wait restarting when the
nonce moves late in the window; a later nonce consumed by no request of
this wallet holds the account with the reason `gap` until it is assumed
in turn; and a completed refund
in the MCA is discovered as a balance of unknown origin and swept without
the operation that caused it.

A business, delivery, or sweep that succeeds against the mock is not
evidence the deployed contracts accept it. The mock simplifies:

- storage: verifier and Burrow payouts register their recipients with the
  token automatically, ft_transfer_call to a recipient is not checked for
  registration, and storage deposits are not priced against storage used;
- attached deposits: the one-yoctoNEAR deposits NEP-141 and Burrow
  require are not checked, and gas is neither metered nor limited;
- Burrow: a withdrawal checks only the account's own supply, not the
  asset's available liquidity; interest is added only when a test calls
  `Accrue`, which raises the pool's balance and so each share's worth;
  collateral exists only as a test sets it (`SetCollateral`); there is no
  price oracle or borrowing;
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
