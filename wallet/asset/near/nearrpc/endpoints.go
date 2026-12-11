// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package nearrpc

import "github.com/bisoncraft/caribou/util"

// DefaultRPCEndpoints ranks public RPC providers per network, best
// first, for ordinary reads with failover and for transaction broadcasts
// (the active endpoint only, see Client.CallActive). rpc.mainnet.near.org
// is deprecated and aggressively rate-limited but still answers, so it
// remains as a last resort. All listed endpoints were verified to serve
// the block, query, gas_price, and tx method families. near.lava.build
// was removed (2026-09-01) after Lava discontinued the keyless public
// endpoint. rpc.intea.rs is not listed here: an earlier evaluation saw it
// answer 429 to keyless tx and send_tx calls, and a broadcast sent to an
// endpoint that refuses it that way cannot be told apart from one that
// may have been accepted. It votes in quorum reads only
// (DefaultQuorumEndpoints).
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

// DefaultQuorumEndpoints are the endpoints asked by a quorum read
// (Client.CallQuorum) per network, kept apart from DefaultRPCEndpoints so a
// voter never receives ordinary reads or broadcasts. On mainnet each was
// run by a different operator when checked (2026-12-10): FastNEAR
// (free.rpc.fastnear.com), dRPC (near.drpc.org) and Intear (rpc.intea.rs).
// rpc.mainnet.near.org is not one: its status reported node keys shared
// with FastNEAR's endpoints, so it would likely be a second FastNEAR vote.
// Those observations do not guarantee independent infrastructure. Intear
// adds a "note" member beside the JSON-RPC result, which decoding ignores,
// and delays keyless requests by a second. A network without an entry uses
// its DefaultRPCEndpoints.
var DefaultQuorumEndpoints = map[util.Network][]string{
	util.Mainnet: {
		"https://free.rpc.fastnear.com",
		"https://near.drpc.org",
		"https://rpc.intea.rs",
	},
}

// DefaultArchivalRPCEndpoints ranks archival RPC providers per network.
// Regular endpoints garbage-collect transactions after a few epochs
// (roughly two to three days); TxStatus falls back to these for older
// transactions. Both mainnet endpoints were verified on 2026-11-17 to serve
// EXPERIMENTAL_tx_status, block, and historical query requests for
// transactions the regular endpoints report as unknown. Both were observed
// served by one operator's node pool; they never vote in a quorum.
var DefaultArchivalRPCEndpoints = map[util.Network][]string{
	util.Mainnet: {
		"https://archival-rpc.mainnet.fastnear.com",
		"https://archival-rpc.mainnet.near.org",
	},
}
