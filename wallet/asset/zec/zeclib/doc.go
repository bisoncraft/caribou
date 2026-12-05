// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

/*
Package zeclib is a Zcash light wallet backend for Go. It keeps a wallet
database in sync with the chain through a lightwalletd server, reports
accounts, addresses, balances, sync progress and the history of
transactions, and sends payments. Config.OnChange tells a consumer when the
database may have changed, and Config.OnRewind when the wallet rewound. [ParseAddress] reads an address without a wallet,
and [Wallet.HeightForTime] finds a birthday height for a seed's creation
time.

Ironwood, the pool added by NU6.3, is the only shielded pool the wallet
spends from. An account's spendable funds are in the Ironwood pool and in
transparent outputs, and its addresses have no Sapling receiver. The wallet
pays Sapling receivers, making Sapling outputs for such a payment. The wallet hands out no Sapling address, makes no Sapling change and spends
no Sapling note. A Sapling note paid to an address of the same seed made
elsewhere is stored, counted only in AccountBalance.Total, and not spendable. The amount of a payment from the
wallet's pools into the Sapling pool is public in the transaction's Sapling
value balance.

The wallet logic is librustzcash, the Rust library behind the Zcash mobile
wallets, reached through generated bindings. The package is organized the way
the Zcash Android wallet SDK is:

  - A Rust crate (the rust directory) wraps the librustzcash wallet database
    in a small set of synchronous calls: create an account, store subtree
    roots, update the chain tip, suggest scan ranges, scan a batch of blocks,
    rewind, store full transactions and unspent outputs, estimate and create
    transactions, list the history, and parse addresses. It does no
    networking and starts no threads.
  - Package walletrpc is the lightwalletd gRPC client, generated from the
    protocol's .proto files.
  - This package talks to the server, decides what to download, hands blocks
    to the Rust backend, and recovers from chain reorganizations. Everything
    that runs for a long time is a goroutine here, so it is controlled with a
    context.Context and awaited with a sync.WaitGroup like any other Go code.

# Use

Open opens or creates a wallet database. A new wallet needs an account, which
[Wallet.CreateAccount] derives from a seed. [Wallet.Connect] starts syncing
and returns a WaitGroup that is done when syncing has fully stopped, which
happens when the context passed to Connect is cancelled:

	w, err := zeclib.Open(&zeclib.Config{
		DBPath:  filepath.Join(dir, "wallet.sqlite"),
		Network: zeclib.Mainnet,
	}, nil)
	if err != nil {
		return err
	}
	// Close stops syncing if it is still running, waits for it, and
	// releases the database.
	defer w.Close()

	// Syncing runs in the background until ctx is cancelled or the wallet
	// is closed. The WaitGroup is done when it has stopped.
	wg, err := w.Connect(ctx)
	if err != nil {
		return err
	}
	<-ctx.Done()
	wg.Wait()

Connect does not need the server to be reachable. The wallet keeps trying to
reach it, and [Wallet.SyncStatus] reports whether it is connected, how far it
has scanned, and the last error. A wallet that was stopped can be connected
again.

On mainnet and testnet the configuration needs no server. The wallet uses the
public servers the package lists, and moves to the next one when the one it
uses fails, follows other consensus rules than the wallet, or has a node that
is behind the chain. Config.Server names a single server to use in their
place.

# Building

The Rust backend is linked statically and is only compiled in with the "zec"
build tag and cgo. Without the tag, Open returns [ErrNotBuilt] and the rest
of the package still compiles, so code that imports it builds everywhere.
build.sh builds the static library and regenerates the bindings. See
README.md.

# Seeds

The wallet stores no seed. A call that takes one (Open, CreateAccount,
IsSeedRelevant, Send, SendMax) passes it to the Rust backend, which erases
the copy it works with when the call returns. Other copies are not erased.
The generated bindings write the seed into a bytes.Buffer and copy it out
with io.ReadAll, and both copies stay in Go memory until the garbage
collector reuses it. The Rust side reads the seed out of the buffer it
receives and frees that buffer without zeroing it (uniffi_core 0.31.2). The
caller's own slice is the caller's to clear.

# Privacy

A lightwalletd server learns the block ranges a wallet downloads, the
transparent addresses it asks about, the IDs of the transactions it fetches
in full (among them the transaction of each unspent transparent output the
wallet records), the transactions the wallet broadcasts and checks on, and
the birthday of an account created with [Wallet.CreateAccount] or looked up
with [Wallet.HeightForTime].
[Wallet.CreateAccountWithTreeState] keeps the birthday from the server, and
Config.Dialer routes the connection through a proxy.
*/
package zeclib
