//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"strings"
	"testing"
)

// TestNewAppPasswordLength checks that a new app password shorter than
// MinAppPasswordLength is refused when the client is initialized, when the
// password is changed and when it is reset, and that the length counts
// characters, not bytes.
func TestNewAppPasswordLength(t *testing.T) {
	short := []byte("1234567")
	// Eight characters in 16 bytes.
	wide := []byte("ééééééé")
	if len(wide) <= MinAppPasswordLength {
		t.Fatal("test password is not wider in bytes than in characters")
	}

	if err := checkNewAppPassword(short); err == nil {
		t.Fatal("no error for a seven character password")
	}
	if err := checkNewAppPassword([]byte("12345678")); err != nil {
		t.Fatalf("error for an eight character password: %v", err)
	}
	if err := checkNewAppPassword(wide); err == nil {
		t.Fatal("no error for seven characters in more than eight bytes")
	}

	rig := newTestRig()
	defer rig.shutdown()
	tCore := rig.core

	if err := tCore.ChangeAppPass(tPW, short); err == nil || !strings.Contains(err.Error(), "at least") {
		t.Fatalf("ChangeAppPass error = %v, want the length error", err)
	}
	if err := tCore.ResetAppPass(short, "any seed"); err == nil || !strings.Contains(err.Error(), "at least") {
		t.Fatalf("ResetAppPass error = %v, want the length error", err)
	}

	tCore.credentials = nil
	rig.db.creds = nil
	if _, err := tCore.InitializeClient(short, nil); err == nil || !strings.Contains(err.Error(), "at least") {
		t.Fatalf("InitializeClient error = %v, want the length error", err)
	}
	if rig.db.creds != nil {
		t.Fatal("credentials were stored for a short password")
	}
}

// TestFundsActionsNeedPassword checks that the actions that move funds refuse
// an empty app password instead of skipping the check.
func TestFundsActionsNeedPassword(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	tCore := rig.core
	wallet, _ := newTWallet(tUTXOAssetA.ID)
	tCore.wallets[tUTXOAssetA.ID] = wallet

	for _, pw := range [][]byte{nil, {}} {
		if _, err := tCore.Send(pw, tUTXOAssetA.ID, 1e8, "addr", false, 1, nil); err == nil || !strings.Contains(err.Error(), "password is required") {
			t.Errorf("Send error = %v, want the password to be required", err)
		}
		if _, err := tCore.EstablishTrustline(pw, tUTXOAssetA.ID); err == nil || !strings.Contains(err.Error(), "password is required") {
			t.Errorf("EstablishTrustline error = %v, want the password to be required", err)
		}
	}
}
