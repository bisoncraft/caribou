// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package nearrpc

import "github.com/bisoncraft/caribou/util"

// DefaultRPCEndpoints ranks public RPC providers per network, best
// first. rpc.mainnet.near.org is deprecated and aggressively
// rate-limited but still answers, so it remains as a last resort.
// All listed endpoints were verified to serve the block, query,
// gas_price, and tx method families. near.lava.build was removed
// (2026-09-01) after Lava discontinued the keyless public endpoint;
// rpc.intea.rs was evaluated as a replacement but 429s on tx/send_tx
// for unauthenticated callers while still answering cheap reads —
// since sendTx has no endpoint failover (it sends to whichever
// endpoint last answered any call), that combination can silently
// fail a real broadcast, so it was left out rather than added.
var DefaultRPCEndpoints = map[util.Network][]string{
	util.Mainnet: {
		"https://free.rpc.fastnear.com",
		"https://near.drpc.org",
		"https://rpc.mainnet.near.org",
	},
	util.Testnet: {
		"https://test.rpc.fastnear.com",
		"https://rpc.testnet.near.org",
	},
	util.Simnet: {
		// The NEAR sandbox harness (util/testing/near/harness.sh)
		// publishes its RPC on this port.
		"http://localhost:23456",
	},
}

// DefaultArchivalRPCEndpoints ranks archival RPC providers per network.
// Regular endpoints garbage-collect transactions after a few epochs
// (roughly two to three days); TxStatus falls back to these for older
// transactions. Both mainnet endpoints were verified on 2026-11-17 to serve
// EXPERIMENTAL_tx_status, block, and historical query requests for
// transactions the regular endpoints report as unknown.
var DefaultArchivalRPCEndpoints = map[util.Network][]string{
	util.Mainnet: {
		"https://archival-rpc.mainnet.fastnear.com",
		"https://archival-rpc.mainnet.near.org",
	},
}
