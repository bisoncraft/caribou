// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package encrypt

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"runtime"

	"github.com/bisoncraft/caribou/util/encode"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// Crypter is an interface for an encryption key and encryption/decryption
// algorithms. Create a Crypter with the NewCrypter function.
type Crypter interface {
	// Encrypt encrypts the plaintext.
	Encrypt(b []byte) ([]byte, error)
	// Decrypt decrypts the ciphertext created by Encrypt.
	Decrypt(b []byte) ([]byte, error)
	// Serialize serializes the Crypter. Use the Deserialize function to create
	// a Crypter from the resulting bytes. Deserializing requires the password
	// used to create the Crypter.
	Serialize() []byte
	// Close zeros the encryption key. The Crypter is useless after closing.
	Close()
}

const (
	// defaultTime is the default time parameter for argon2id key derivation.
	// With defaultMem it is the second recommended option of RFC 9106. A
	// Crypter made with an earlier, lower default still deserializes with the
	// parameters it was made with.
	defaultTime = 3
	// defaultMem is the default memory parameter for argon2id key derivation.
	defaultMem = 64 * 1024
	// KeySize is the size of the encryption key.
	KeySize = 32
	// SaltSize is the size of the argon2id salt.
	SaltSize = 16
	// maxTime and maxMem are the largest argon2id parameters we will accept when
	// deserializing. Key derivation runs before the password can be verified, so
	// out-of-range parameters from a corrupt record would otherwise hang the app
	// (time) or attempt an oversized allocation (memory). newArgonPolyCrypter is
	// the only writer and always uses the defaults above, so these only need
	// enough slack to tolerate a future increase of those defaults. maxTime is
	// a fixed number rather than a multiple of defaultTime, so raising the
	// default doesn't also raise the cost of a corrupt record.
	maxTime = 6
	maxMem  = 2 * defaultMem // 128 MiB, in KiB
)

// Big-endian encoder.
var intCoder = encode.IntCoder

// ErrIncorrectPassword is returned by Deserialize when the password is wrong.
var ErrIncorrectPassword = errors.New("incorrect password")

// Key is 32 bytes.
type Key [KeySize]byte

// Salt is randomness used as part of key derivation. This is different from the
// nonce generated during xchacha20poly1305 encryption, which is shorter.
type Salt [SaltSize]byte

// newSalt is the constructor for a salt based on randomness from crypto/rand.
func newSalt() Salt {
	var s Salt
	_, err := rand.Read(s[:])
	if err != nil {
		panic("newSalt: " + err.Error())
	}
	return s
}

// argonParams is a set of parameters for key derivation.
type argonParams struct {
	time    uint32
	memory  uint32
	threads uint8
}

// NewCrypter derives an encryption key from a password string.
func NewCrypter(pw []byte) Crypter {
	return newArgonPolyCrypter(pw)
}

// Deserialize deserializes the Crypter for the password.
func Deserialize(pw, encCrypter []byte) (Crypter, error) {
	ver, pushes, err := encode.DecodeBlob(encCrypter)
	if err != nil {
		return nil, err
	}
	switch ver {
	case 0:
		return decodeArgonPoly_v0(pw, pushes)
	default:
		return nil, fmt.Errorf("unknown Crypter version %d", ver)
	}
}

// argonPolyCryper is an encryption algorithm based on argon2id for key
// derivation and xchacha20poly1305 for symmetric encryption.
type argonPolyCrypter struct {
	key    Key
	tag    [sha256.Size]byte
	salt   Salt
	params *argonParams
}

// newArgonPolyCrypter is the constructor for an argonPolyCrypter.
func newArgonPolyCrypter(pw []byte) *argonPolyCrypter {
	salt := newSalt()
	threads := uint8(runtime.NumCPU())

	keyB := argon2.IDKey(pw, salt[:], defaultTime, defaultMem, threads, KeySize*2)
	// The argon2id key is split into two keys, The encryption key is the first 32
	// bytes.
	var encKey Key
	copy(encKey[:], keyB[:KeySize])
	// MAC key is the second 32 bytes.
	macKey := keyB[KeySize:]

	c := &argonPolyCrypter{
		key:  encKey,
		salt: salt,
		params: &argonParams{
			time:    defaultTime,
			memory:  defaultMem,
			threads: threads,
		},
	}
	// Use the mac key and the serialized parameters to generate the
	// authenticator.
	c.tag = macTag(macKey, c.serializeParams())
	return c
}

// macTag computes the HMAC-SHA256 authenticator over msg keyed by macKey. It is
// used to verify the password on deserialization.
func macTag(macKey, msg []byte) [sha256.Size]byte {
	h := hmac.New(sha256.New, macKey)
	h.Write(msg)
	var tag [sha256.Size]byte
	copy(tag[:], h.Sum(nil))
	return tag
}

// Encrypt encrypts the plaintext.
func (c *argonPolyCrypter) Encrypt(plainText []byte) ([]byte, error) {
	boxer, err := chacha20poly1305.NewX(c.key[:])
	if err != nil {
		return nil, fmt.Errorf("aead error: %w", err)
	}
	nonce := make([]byte, boxer.NonceSize())
	_, err = rand.Read(nonce)
	if err != nil {
		return nil, fmt.Errorf("nonce generation error: %w", err)
	}
	cipherText := boxer.Seal(nil, nonce, plainText, nil)
	return encode.BuildyBytes{0}.AddData(nonce).AddData(cipherText), nil
}

// Decrypt decrypts the ciphertext created by Encrypt.
func (c *argonPolyCrypter) Decrypt(encrypted []byte) ([]byte, error) {
	ver, pushes, err := encode.DecodeBlob(encrypted)
	if err != nil {
		return nil, fmt.Errorf("DecodeBlob: %w", err)
	}
	if ver != 0 {
		return nil, fmt.Errorf("only version 0 encryptions are known. got version %d", ver)
	}
	if len(pushes) != 2 {
		return nil, fmt.Errorf("expected 2 pushes. got %d", len(pushes))
	}
	boxer, err := chacha20poly1305.NewX(c.key[:])
	if err != nil {
		return nil, fmt.Errorf("aead error: %w", err)
	}
	nonce, cipherText := pushes[0], pushes[1]
	if len(nonce) != boxer.NonceSize() {
		return nil, fmt.Errorf("incompatible nonce length. expected %d, got %d", boxer.NonceSize(), len(nonce))
	}
	plainText, err := boxer.Open(nil, nonce, cipherText, nil)
	if err != nil {
		return nil, fmt.Errorf("aead.Open: %w", err)
	}
	return plainText, nil
}

// Serialize serializes the argonPolyCrypter.
func (c *argonPolyCrypter) Serialize() []byte {
	return c.serializeParams().AddData(c.tag[:])
}

// serializeParams serializes the argonPolyCrypter parameters, without the
// HMAC auth tag.
func (c *argonPolyCrypter) serializeParams() encode.BuildyBytes {
	return encode.BuildyBytes{0}.
		AddData(c.salt[:]).
		AddData(encode.Uint32Bytes(c.params.time)).
		AddData(encode.Uint32Bytes(c.params.memory)).
		AddData([]byte{c.params.threads})
}

// Close zeros the key. The argonPolyCrypter is useless after closing.
func (c *argonPolyCrypter) Close() {
	for i := range c.key {
		c.key[i] = 0
	}
}

// decodeArgonPoly_v0 decodes an argonPolyCrypter from the pushes extracted from
// a version 0 blob.
func decodeArgonPoly_v0(pw []byte, pushes [][]byte) (*argonPolyCrypter, error) {
	if len(pushes) != 5 {
		return nil, fmt.Errorf("decodeArgonPoly_v0 expected 5 pushes, but got %d", len(pushes))
	}
	saltB, tagB := pushes[0], pushes[4]
	timeB, memB, threadsB := pushes[1], pushes[2], pushes[3]

	if len(saltB) != SaltSize {
		return nil, fmt.Errorf("expected salt of length %d, got %d", SaltSize, len(saltB))
	}
	var salt Salt
	copy(salt[:], saltB)

	if len(timeB) != 4 {
		return nil, fmt.Errorf("time parameter encoding length is incorrect. expected 4, got %d", len(timeB))
	}

	if len(memB) != 4 {
		return nil, fmt.Errorf("memory parameter encoding length is incorrect. expected 4, got %d", len(memB))
	}

	if len(threadsB) != 1 {
		return nil, fmt.Errorf("threads parameter encoding length is incorrect. expected 1, got %d", len(threadsB))
	}

	if len(tagB) != sha256.Size {
		return nil, fmt.Errorf("mac authenticator of incorrect length. wanted %d, got %d", sha256.Size, len(tagB))
	}
	var tag [sha256.Size]byte
	copy(tag[:], tagB)

	// Create the argonPolyCrypter.
	params := &argonParams{
		time:    intCoder.Uint32(timeB),
		memory:  intCoder.Uint32(memB),
		threads: threadsB[0],
	}
	// argon2.IDKey panics on a zero time or threads parameter, runs time passes
	// over the whole buffer, and allocates memory KiB eagerly, all before the
	// HMAC below can reject a bad password. The parameters must be rejected here
	// rather than passed through.
	if params.time < 1 || params.time > maxTime {
		return nil, fmt.Errorf("time parameter %d out of range [1, %d]", params.time, maxTime)
	}
	if params.threads < 1 {
		return nil, fmt.Errorf("threads parameter must be at least 1")
	}
	if params.memory > maxMem {
		return nil, fmt.Errorf("memory parameter %d exceeds the maximum of %d", params.memory, maxMem)
	}
	c := &argonPolyCrypter{
		salt:   salt,
		tag:    tag,
		params: params,
	}

	// Prepare the key.
	keyB := argon2.IDKey(pw, c.salt[:], params.time, params.memory, params.threads, KeySize*2)

	// Check the HMAC auth to verify the password.
	macKey := keyB[KeySize:]
	expTag := macTag(macKey, c.serializeParams())
	if !hmac.Equal(c.tag[:], expTag[:]) {
		return nil, ErrIncorrectPassword
	}

	// Copy the key.
	copy(c.key[:], keyB[:KeySize])

	return c, nil
}
