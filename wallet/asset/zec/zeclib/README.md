# zeclib

zeclib is a Zcash light wallet backend for Go. It keeps a wallet database in
sync with the chain through a lightwalletd server and reports accounts,
addresses, balances and sync progress. The wallet logic is
[librustzcash](https://github.com/zcash/librustzcash), reached through
generated bindings.

It also sends: it estimates fees, builds, proves and signs payments with
librustzcash, broadcasts them, and broadcasts them again until they are mined
or expire. It reads an account's transaction history. The `asset.Wallet`
implementation in `wallet/asset/zec` builds on it.

Ironwood, the pool that NU6.3 adds, is the only shielded pool the wallet
spends from. An account's spendable funds are in the Ironwood pool and in
transparent outputs. No account begins before NU6.3, and there is no
migration of funds out of the older pools. The wallet pays Sapling
receivers; it hands out no Sapling address, makes no Sapling change and
spends no Sapling note. A Sapling note paid to an address of the same seed
made elsewhere is stored, counted only in `AccountBalance.Total`, and not
spendable.

## Usage

```go
w, err := zeclib.Open(&zeclib.Config{
    DBPath:  filepath.Join(dir, "wallet.sqlite"),
    Network: zeclib.Mainnet,
}, nil)
if err != nil {
    return err
}
// Close stops syncing if it is still running, waits for it, and releases
// the database.
defer w.Close()

// A new wallet needs an account.
acct, err := w.CreateAccount(ctx, &zeclib.AccountParams{Name: "main", Seed: seed})
if err != nil {
    return err
}

// Syncing runs in the background until ctx is cancelled or the wallet is
// closed.
wg, err := w.Connect(ctx)
if err != nil {
    return err
}

addr, err := w.Address(acct.ID)
if err != nil {
    return err
}
fmt.Println("receive at", addr)

// The WaitGroup is done when syncing has stopped.
<-ctx.Done()
wg.Wait()
```

| Call | Purpose |
| ---- | ------- |
| `Open`, `Close` | Open or create the wallet database, and release it. |
| `CreateAccount`, `CreateAccountWithTreeState` | Derive an account from a seed. The second takes the birthday tree state from the caller instead of the server. |
| `Connect` | Start syncing. Returns a `*sync.WaitGroup` that is done when syncing has stopped. |
| `Config.Server` | One server to use in place of the public servers the package lists. Needed on regtest only. |
| `SyncStatus`, `Config.OnSyncStatus` | Connection state, scan progress, the last error, and the last error of the transparent address requests. |
| `Summary` | Balances per account and scan progress, read from the database. |
| `Address`, `NewAddress`, `TransparentAddresses` | Unified and transparent addresses of an account. |

The Go documentation of each call has the details.

## Design

The package follows the structure of the Zcash Android wallet SDK: a Rust
backend holds the wallet database and the host language does everything
else.

| Part | Location | Role |
| ---- | -------- | ---- |
| Rust backend | `rust/` | Wraps `zcash_client_sqlite` and `zcash_client_backend` in a small set of synchronous calls: open, create account, store subtree roots, update chain tip, suggest scan ranges, scan a batch of blocks, rewind, summarize. No networking and no threads. |
| Bindings | `internal/ffi/` | Go bindings generated from the compiled crate by uniffi-bindgen-go. |
| Protocol | `walletrpc/` | The lightwalletd gRPC client, generated from the `.proto` files of [lightwallet-protocol](https://github.com/zcash/lightwallet-protocol). |
| Wallet | this directory | The public API. Talks to the server, decides what to download, hands blocks to the backend, recovers from reorganizations. |

Because the Rust side only answers short calls, everything long-running is a
goroutine in Go. `Wallet.Connect` takes a `context.Context` and returns a
`*sync.WaitGroup`, as a `util.Connector` does. Cancelling the context stops
syncing. The WaitGroup is done when no goroutine of the wallet is running and
the server connection is closed, and the wallet can then be connected again.
No cancellation crosses into Rust: a stop waits at most for the scan of one
batch of blocks.

Blocks and tree states cross the FFI boundary as protobuf-encoded bytes.
Nothing is stored on disk besides the wallet database.

### Sync

One sync cycle, in `sync.go`, follows the flow that `zcash_client_backend`
documents:

1. On the first cycle of a connection, check that the server is on the
   wallet's network, and store the roots of completed Ironwood subtrees that
   it reports. The roots let the wallet scan recent blocks first. A server
   without them is used anyway, and the wallet scans in order.
2. Fetch the chain tip. If the wallet's block at the tip height differs from
   the server's, rewind.
3. Tell the wallet the tip. Fetch and store the history of the transparent
   addresses that have not been asked about on this connection, and record
   the unspent transparent outputs of the account's addresses, as described
   under [Transparent funds](#transparent-funds). An account's outputs are
   queried only when the tip or the account's addresses have changed since
   the last query. A failure of these requests does not end the cycle, as
   described below.
4. Ask the wallet which block range it most wants scanned, download the start
   of it, scan it, and ask again until it wants nothing. A batch that does not
   connect to the blocks already scanned is a reorganization: rewind and start
   the cycle over.
5. Answer the wallet's requests for transaction data: the status of
   transactions it has not seen mined, full transactions for their memos and
   transparent parts, and the history of its transparent addresses. A full
   transaction has to be the one asked for, and one with another ID is not
   stored. A request that fails on its own account, such as a transaction the
   server rejects, one the wallet cannot parse, or one other than the one
   asked for, is retried later with a growing delay and does not fail the
   cycle.

A synced wallet repeats the cycle at a randomized interval. A failed cycle is
retried with exponential backoff, and `Wallet.SyncStatus` carries the error.
The backoff starts over after a cycle that scanned blocks before it failed,
so a restore that loses its connection again and again is not made to wait
longer each time.

A server can fail the requests of step 3 and still serve blocks, for
example one that lacks the call for unspent outputs. Such a failure does not
end the cycle and leaves the wallet's pace unchanged: the wallet goes on to
scan blocks, and a synced wallet still polls at its interval. The error is
reported in `SyncStatus.TransparentErr`, apart from `SyncStatus.Err`, and
the transparent balance can be out of date while it is set. The requests
are made again after a delay of their own, which grows with each
consecutive failure, so a server that keeps failing them is not sent the
wallet's addresses at every poll. A failed cycle starts the delay over.

### Transparent funds

Transparent addresses are derived in order, on a chain of addresses for
receiving and a chain of change addresses. The wallet watches every address
up to the last used one on each chain, and the unused ones after it: 10 for
receiving and 5 for change, or more for receiving when the account's first
address lies further out. An address counts as used once the wallet has
stored an output that pays it, spent or not. A unified address with a
transparent receiver takes the next unused address, and `NewAddress` returns
`ErrAddressGapLimit` when they are used up.

The balance comes from the unspent outputs of the watched addresses, which
the server is asked for. Those do not show that an address was used if
nothing at it is unspent any more, and a wallet restored from a seed would
then stop at the first run of emptied addresses and miss the funds behind
it. So the wallet also asks for the history of its unused addresses, and
stores it:

- The history is asked for from the account's birthday on, as the unspent
  outputs are until the wallet knows of a use. Nothing from below the
  birthday is brought into the wallet. It scans no blocks there, so the
  shielded notes of a transaction from below the birthday would never become
  spendable, and the wallet would not see them spent.
- An address with a history counts as used, the wallet then watches further,
  and the addresses that come into view are asked about in turn. The walk
  ends when no unused address has a history.
- An address is asked about when the wallet is connected, and again after a
  sync attempt has failed, because an unused address can have been paid and
  emptied while the wallet was out of touch. A wallet that is up to date
  makes one history request per unused address each time, 15 for most
  accounts. A restore makes one more for each used address: a seed of which
  1,000 receive addresses were used takes 1,015.
- An address that has been picked is asked about until the server has
  answered, also when a payment has made it a used one in the meantime.
- A server that refuses a history request does not stop the sync, and the
  address is asked about again later. A server that cannot be reached for
  them does not stop the scan of blocks either. The failure is reported in
  `SyncStatus.TransparentErr`, and the walk is tried again after a delay.

An unspent output is recorded only once the wallet holds the transaction
that created it. The wallet tells a coinbase output from a regular one only
by that transaction, and a payment never spends a coinbase output: a
coinbase output recorded without its transaction would pass for a regular
one, and a payment that spent it would be refused by the network. So the
transaction of each unspent output the server reports is fetched, unless the
history of the address brought it already, and its outputs wait until it is
stored. A transaction the server cannot give, for example because a
reorganization removed it, is asked for again after a delay that grows with
each failure. A connection that fails during a fetch does not end the cycle:
it is reported in `SyncStatus.TransparentErr`, like a failed query for the
outputs. This costs one request for each transparent payment received at an
address the wallet already knows to be used.

The fetched transaction has to be the one asked for, reported mined at the
height the server listed its outputs at, and kept by the wallet as one that
pays it. A transaction the server reports in its mempool, on a fork or at
another height was moved by a reorganization after the listing, and its
outputs wait for the next query. Each output is checked against the stored
transaction, by index, script and value, and one the transaction does not
have is not recorded. An output that waits is in no balance, and
`SyncStatus.TransparentErr` reports it with `ErrOutputUnrecorded` until it
is recorded, in one error with a failure of the requests when both apply.
`SyncStatus.Err` is then left to the error that ended a cycle. The server is
asked about the output again in every cycle, except while the requests for
the transparent addresses are put off after a failure.

Limits:

- At least 10 unused receive addresses are watched. Wallets that follow
  BIP 44 commonly allow 20, so a seed from such a wallet can have a gap that
  this wallet does not cross.
- Transactions in the mempool are not seen.
- An unused address that is paid and emptied between two polls of a
  connected wallet goes unnoticed until the wallet is connected again or a
  sync attempt fails.
- Use of an address from below the account birthday is not followed. An
  address that was used only below the birthday counts as unused, an output
  it received there is not found, and neither are funds behind a run of such
  addresses. A restored account has to be given a birthday at or below the
  first block in which its addresses were used.
- The addresses still to be asked about are not kept across a restart. An
  address that a payment made a used one before the server had answered for
  it is then not asked about again, and an output of it from below the
  height at which the query for unspent outputs begins stays unseen. That
  height is the account birthday while the wallet knows of no use, and the
  first use among the most recently used addresses after that.

### Sending

`EstimateTransfer` and `Send` pay one recipient. A unified address is paid at
its Orchard receiver, which lands in the Ironwood pool, and without one at
its Sapling receiver, which lands in the Sapling pool; a Sapling address is
paid there too. A unified address with neither is paid at its transparent
receiver only if it has no other receiver: a receiver of a kind the wallet
does not know can be a shielded one, and paying the transparent receiver of
an address that offers a shielded one would make public what the recipient
asked to keep shielded. Such an address is refused with an error that names
the address of its transparent receiver alone, which can be paid knowingly.
A TEX address and a unified address with no receiver the wallet pays are
refused too. The expiry of a unified address is honored whichever receiver
is paid.

The wallet hands out no Sapling address, makes no Sapling change and spends
no Sapling note. A payment to a Sapling receiver has two Sapling outputs (the bundle is padded to two), and
the amount moving into the Sapling pool is public in the transaction's
Sapling value balance; the padding hides only which output is the payment.
It is not as private as a payment within the Ironwood pool. Its fee counts
the two outputs: at least 20,000 zatoshis from notes, 25,000 from one
transparent output with change. The outputs are proven with the Sapling
output parameters, 3,592,860 bytes compiled in from the
wagyu-zcash-parameters-6 crate, checked against their BLAKE2b-512 hash and
loaded at the first such payment; the spend parameters are not needed. The
account's viewing key still has a Sapling key, so a Sapling note paid to an
address of the same seed made elsewhere is stored, counted only in
`AccountBalance.Total`, and not spendable.

A payment spends the
account's transparent outputs first, other than coinbase outputs, and
Ironwood notes for the rest, and its change goes to the Ironwood pool.
Change below the marginal fee of 5,000 zatoshis is refused with
`*DustChangeError`. `EstimateSendMax` and `SendMax` send everything one
transaction can take, with no change.

Each send is checked before it is built: one transaction, nothing in the
Orchard pool, nothing in the Sapling pool but a payment to a Sapling
recipient, no more than 165 shielded actions, Ironwood actions and Sapling
outputs together (half of what ZIP 218 lets a block hold, a policy of the
wallet's), a size a block can hold, and the caller's fee limit. A
transparent payment below 54 zatoshis, the smallest output nodes relay, is
refused.

Once `Send` has created a transaction it is pending, whatever the broadcast
returns: its inputs count as spent until it is mined or expires. A
transaction the server does not know is broadcast again by the sync loop,
with a delay that doubles with each check, until it is mined or expires. A
failed broadcast is never answered by creating a second transaction.

The wallet database frees the inputs of a created transaction once the chain
tip it was told passes the transaction's expiry, and the tip is told before
the blocks up to it are scanned. A send is therefore refused with
`ErrNotSynced` while a created transaction has passed its expiry at the tip
and its fate is not known: the blocks through its expiry are not all
scanned, or, for a transaction a scan cannot see, its status request is
still open. The database records a server's report that the transaction is
not mined at the wallet's chain tip, not the server's, and closes the request
once that height is at or above the expiry. Such a report is therefore taken
only from a server that has the blocks through the wallet's chain tip or
through the transaction's expiry height. A server behind both, which can be
one the wallet moved to after an earlier server took it further, lacks some
of the blocks the transaction can be mined in. The tip read at the start of a
sync cycle can be out of date by the time the server answers, so after the
answer the server is asked for its block at that height, which must exist
and match the block the wallet scanned there. Otherwise the request stays
open and is put off like a failed one. None of this applies to a status
request while the expiry is above the wallet's chain tip: a report recorded
below the expiry leaves the request open, so it is taken from any server and
nothing is put off. A transaction leaves the rebroadcast inventory once the
greatest scanned height reaches its expiry and it is not recorded as mined, not on
the tip alone. The greatest scanned height does not prove that every lower
block was scanned, and while the scan lags the real chain a transaction
already past its expiry stays listed and can be sent again, which nodes
refuse.

### History

`Transactions` pages through an account's history in the order the wallet
discovered transactions, from the start or from a watermark.
`OpenTransactions` lists the records that can still change, and
`Transaction` reads one. Each read carries the chain tip it was made against.
`Config.OnChange` reports that the sync loop wrote to the wallet database, at
most once a second during a cycle and once more at its end; a consumer
compares what it holds with what it reads. `Config.OnRewind` reports each
rewind with the height rewound to. A transaction above it can be scanned
again at another height before a consumer reads, without ever showing as
unmined, so a consumer that keeps a copy of the history reads it again in
full.

### Addresses and birthdays

`ParseAddress` tells the kind of an address, the receivers of a unified
address with an address for each that a sender can pay on its own, its
expiry, and how a payment to it would be made, without a database or a
server. `OwnsAddress` asks the database whether an address is the wallet's.
`HeightForTime` maps the time a seed was made, less a margin the caller
chooses, to a birthday height, from the block times of the server.

### Servers

On mainnet and testnet the configuration needs no server. `servers.go` lists
public lightwalletd servers for both networks, and the wallet uses them in
the order of the list:

- It starts with the first server and stays with it while it works.
- A server that fails is left for the next one: it cannot be reached, it is
  on another network, a call the wallet syncs with fails, or a reply is
  malformed. A call also fails when the node behind lightwalletd does, which
  lightwalletd reports with a status such as `Internal` while the node
  restarts. A call that the server rejects as `InvalidArgument` does not
  count, because every server rejects a request the wallet got wrong. A
  server that has been working is given a second attempt first, so that one
  failed call does not send the wallet elsewhere. A server is working once
  it has given the wallet a batch of blocks, which covers a restore that has
  yet to finish. After the last server the wallet returns to the first, and
  it waits between rounds, longer with each one.
- A server that serves blocks is kept when its requests about addresses and
  transactions fail. A failure of those for the history and the unspent
  outputs of transparent addresses never counts against a server, and is
  reported in `SyncStatus.TransparentErr`. One of those that follow the
  blocks, for single transactions and for the history of addresses the
  wallet asks about, does not count once the server has brought the wallet
  up to its chain tip, and is reported in `SyncStatus.Err`.
- `CreateAccount` tries each server once, beginning with the one in use, and
  moves on from one that fails in the same way.
- The wallet stays with the server it has moved to for as long as it is
  open. A wallet that is opened again starts with the first server.
- `Config.Server` names one server to use in place of the list. The wallet
  then uses no other. A regtest network has no public servers and needs it.

A server is asked about itself when the wallet turns to it, before anything
that names an address or a transaction. It is asked again once ten minutes
have passed, before the next such request or batch of blocks, also in the
middle of a restore. Two answers make the wallet leave it at once:

- **Another consensus branch.** A node reports the consensus branch of its
  chain tip, and the wallet has one for every height. A server that has
  missed a network upgrade reports the branch from before it, and its chain
  is one that the network left. The wallet reports `ErrConsensusBranch` and
  moves on. A wallet that has missed an upgrade itself finds every server on
  another branch and keeps reporting the error until it is updated.
  `CreateAccount` makes the same check before it takes a tree state.
- **A node that is behind.** A node estimates the height of the chain from
  the time since its tip block. A server whose node puts the chain 24 blocks
  or more ahead of its own tip, half an hour of blocks, is reported as
  `ErrServerStale` and passed over. The wallet then makes one tour of its
  other servers, which ends at the first that works for it. If none does,
  no block may have been found for that long, and the wallet syncs with the
  stale server it started with. A server it passed over as stale was asked
  about itself and for nothing else. A wallet with one server syncs with it
  however far behind it is. The check is off on a regtest network.

Neither check catches a server on a fork whose chain keeps growing under the
rules the wallet knows. Compact blocks carry no proof of work to compare, so
that takes a second server to ask, which the wallet does not do.

Every server the wallet uses learns what "What the server learns" below
lists, the wallet's transparent addresses among it. The lists are ordered so
that the servers of one operator come before those of the next, and the
wallet moves on only when a server fails.

`TestPublicServers` checks the lists. It makes every call the wallet makes
against each server, compares their chain tips and consensus branches, and
checks that each reports an estimated height:

```sh
go test -tags live -run TestPublicServers -v .
```

The lists are brought up to date before each release, which
`docs/release-checklist.md` has an entry for.

### Behavior worth knowing

- **Ironwood is the only shielded pool the wallet spends from.** This
  affects four things.
  - Addresses: a unified address has an Orchard receiver, which receives into
    the Ironwood pool from NU6.3 on, and optionally a transparent receiver. No
    address has a Sapling receiver. An account's viewing key still contains a
    Sapling key, because librustzcash derives every key of an account.
  - Birthdays: no account begins before the NU6.3 activation height, which is
    3,428,143 on mainnet and 4,134,000 on testnet. `CreateAccount` raises an
    earlier birthday to that height, and fails on a chain that has not reached
    it. A regtest network has to activate NU6.3.
  - Balances: `AccountBalance` has an Ironwood and a transparent balance
    only. A Sapling note paid to an address of the same seed made elsewhere
    is stored, counted only in `AccountBalance.Total`, and not spendable.
  - Subtree roots: only Ironwood roots are fetched. librustzcash first scans
    from the start of the oldest incomplete subtree among the trees it has
    roots for, so roots of the Sapling and Orchard trees would only make that
    first range longer.
- **Blocks are downloaded whole.** The lightwalletd protocol can strip pools
  out of compact blocks (`BlockRange.poolTypes`), but the librustzcash 0.25
  scanner checks every block's Sapling and Orchard tree sizes against the
  outputs it was given, so it cannot scan blocks reduced to Ironwood.
- **Checkpoints decide where a rewind lands.** The wallet can rewind only to a
  height where it kept a checkpoint of its note commitment trees, or to any
  height above the newest checkpoint. A rewind lands on the nearest such
  height at or below the requested one, which on a chain with few shielded
  transactions can be well below it. librustzcash keeps a checkpoint for the
  tree state each scanned batch starts from, for every block that adds a note
  commitment, and, from NU6.3 on, for every height of the ZIP 318 anchor grid,
  including heights inside a batch. Grid heights are multiples of the anchor
  interval before NU7 and of three times the interval from NU7 on. The
  interval is 144 on mainnet and 12 on other networks. The Android SDK aligns
  its scan batches with the grid. This package does not need to.
- **A replaced transaction lingers.** After a reorganization the wallet holds
  a transaction from a replaced block as unmined, and counts its value as
  pending, until the transaction is mined again or its expiry height has
  passed.
- **No summary before the first scan.** `Wallet.Summary` returns nil until the
  wallet has an account and has scanned a block.
- **Address checks see mined transactions only.** For some transparent
  addresses the wallet asks for transactions including the mempool. These are
  its ephemeral addresses, which hold funds while a payment to a TEX address
  (ZIP 320) is under way. The server call used returns only mined
  transactions, so the mempool part of the request goes unanswered. Sending to
  TEX addresses will need it.
- **Reads wait for scans.** The backend holds one database connection, so a
  read waits for the batch being scanned. `Config.BatchSize` bounds the wait.
- **What the server learns.** A lightwalletd server sees the block ranges
  downloaded, the wallet's transparent addresses (all of an account's in one
  request for their unspent outputs, repeated only when a block arrives or
  the account's addresses change, and the unused ones at the end of each
  chain in requests for their history), the account's birthday, at which the
  block ranges and those requests begin, and the IDs of transactions fetched
  in full. `CreateAccount` also fetches the tree state of the birthday, and
  `CreateAccountWithTreeState` takes it from the caller instead.
  `Config.Dialer` routes the connection through a proxy. A wallet that has
  moved from one public server to the next has told both.
- **Seeds are not stored.** Account creation derives viewing keys from the
  seed and keeps only those. Every call that takes a seed passes it to the
  Rust side, which erases the copy it works with. The copies made on the way
  are not erased: the generated Go bindings leave two in memory that the
  garbage collector frees (a `bytes.Buffer` and the result of `io.ReadAll`),
  and the Rust side frees the buffer it receives without zeroing it
  (uniffi_core 0.31.2, `try_lift_from_rust_buffer`).

## Building

The Rust backend is linked statically, and only with the `zec` build tag and
cgo. Without the tag the package still compiles, `Open` returns `ErrNotBuilt`,
and the tests that need no backend still run. Code that imports the package
therefore builds without a Rust toolchain.

Requirements:

- Rust 1.89 or newer. Release builds use the version pinned in
  `release/Dockerfile`.
- llvm-objcopy and llvm-ar: `rustup component add llvm-tools`, the tools in
  `PATH`, or ones named by `LLVM_OBJCOPY` and `LLVM_AR`.
- [uniffi-bindgen-go](https://github.com/NordSecurity/uniffi-bindgen-go) at
  the version that matches the `uniffi` crate in `rust/Cargo.toml`:

  ```sh
  cargo install uniffi-bindgen-go \
    --git https://github.com/NordSecurity/uniffi-bindgen-go \
    --rev 0b7fb4ceef12021bd7f790cc516fa9133e001813   # tag v0.7.1+v0.31.0
  ```

From this directory:

```sh
./build.sh
go build -tags zec ./...
```

`build.sh` builds the crate, copies the static library to
`lib/<os>-<arch>/libzeclib.a`, and regenerates `internal/ffi/ffi.go` and
`internal/ffi/ffi.h`. The generated bindings are tracked and the library is
not. The staged library has its LLVM bitcode, its COFF `.drectve` sections
and its `.dwo` members removed, all of which the go command refuses in an
archive named in cgo `LDFLAGS` since Go 1.26.11. The bitcode comes from the
prebuilt `compiler_builtins`, which rustc leaves out of LTO, the directives are
DLL export controls that do nothing for an executable, and the `.dwo` members
are split debug info, some of it empty objects, that define no symbols. `./build.sh --check` also exits with an error if the bindings on disk
were out of date. `CARGO_BUILD_JOBS` limits build parallelism. The first build
compiles about 300 crates.

The bindings are generated on Linux only: the host build reads them from the
crate's shared library, whose name `build.sh` knows for Linux alone. Other
platforms take the static library alone, which `./build.sh --target
GOOS/GOARCH` builds and stages without touching the bindings. It covers
linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64,
android/arm64 and android/amd64, and gomobile's ios/arm64,
iossimulator/arm64 and iossimulator/amd64. It needs the target's Rust
standard library and a C compiler for the target, for the bundled SQLite and
libsecp256k1, named by `TARGET_CC` and `TARGET_AR` when cross compiling:

```sh
rustup target add aarch64-unknown-linux-gnu
TARGET_CC=aarch64-linux-gnu-gcc TARGET_AR=aarch64-linux-gnu-ar \
  ./build.sh --target linux/arm64
CC=aarch64-linux-gnu-gcc CGO_ENABLED=1 GOOS=linux GOARCH=arm64 \
  go build -tags zec ./...
```

Each platform's link flags are in `internal/ffi/link.go`: the static library
and the system libraries rustc lists for it (`--target` prints them). iOS is
the exception. gomobile binds iOS as a static archive that leaves the
library's symbols undefined, and the device and simulator builds share a GOOS
and GOARCH, so `wallet/ios/bind.sh` merges the library into each slice of
the framework it builds. `wallet/android/bind.sh` builds the Android library
itself, unless it is staged already. Release builds compile the library for
every target from the commit being released, in stages that hold no
credential and have no network (`release/common.sh`, `zeclib_stages`), with
the Rust toolchain that `release/Dockerfile` pins.

The librustzcash crates are pinned to exact versions in `rust/Cargo.toml`
because they are released as a matched set. The `uniffi` crate and
uniffi-bindgen-go are upgraded together.

`walletrpc/gen.sh` regenerates the protocol code. The protocol version has to
be the one the pinned `zcash_client_backend` was built against.

## Testing

From this directory:

```sh
# Rust unit tests.
(cd rust && cargo test)

# Go tests that need no backend: the sync logic against an in-memory backend
# and an in-process lightwalletd.
go test ./...

# The same tests against the Rust backend as well, plus the binding tests.
go test -tags zec ./...

# Integration tests against the simnet harness, which has to be running.
# See util/testing/zec/README.md.
go test -tags zec,harness -run TestHarness .
```

The lifecycle and sync tests in `wallet_test.go` run once per backend: always
against the in-memory fake, and against the Rust backend when it is compiled
in. Both get the same synthetic chain of empty blocks from the fake server in
`fakeserver_test.go`. The chain is valid input for the real wallet because its
note commitment trees are empty at every height.

The harness tests mine blocks, receive funds from the harness's alpha funder,
restore a wallet from its seed, and reorganize the chain by two blocks. One
restores the seed of the harness's beta funder from the first block on. The
funder's first transparent address was used and emptied, and the test pays an
address that the wallet watches only because it learned of that use. Another
restores the same seed with a birthday at the chain tip and checks that
nothing from below the birthday comes into the wallet.
