// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package db

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
)

// TestStoreRheaOpDropsStamped checks that the fields Core sets when an
// operation is read for display are not stored, and that the caller's copy
// keeps them.
func TestStoreRheaOpDropsStamped(t *testing.T) {
	dbi, err := New(filepath.Join(t.TempDir(), "coredb"), util.StdOutLogger("db_TEST", util.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbi.Close() })
	d := dbi.(*kvDB)
	at := time.Now().Add(time.Minute)
	op := &RheaOp{ID: "op1", Kind: RheaOpWithdraw, State: RheaStateExecuted, CreatedAt: time.Now(),
		RetryAt: &at, NeedsAttention: true, CanDismiss: true, Outcome: RheaOutcomeActive,
		ReturnedTo:  &RheaReturnedTo{Party: RheaPartyVerifier, Account: "intents.near", Amount: "1"},
		WalletAtoms: "1", InterestToken: "2", Direction: RheaToWallet}
	if err := d.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	if !op.CanDismiss || !op.NeedsAttention || op.RetryAt == nil || op.ReturnedTo == nil {
		t.Fatalf("the caller's copy lost its stamped fields: %+v", op)
	}
	got, err := d.RheaOp("op1")
	if err != nil {
		t.Fatal(err)
	}
	if got.RetryAt != nil || got.NeedsAttention || got.CanDismiss || got.ReturnedTo != nil || got.Outcome != "" ||
		got.WalletAtoms != "" || got.InterestToken != "" || got.Direction != "" {
		t.Fatalf("stamped fields stored: %+v", got)
	}
}
