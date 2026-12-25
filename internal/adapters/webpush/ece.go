// Package webpush seals alerts for phones as Web Push does (RFC 8291): to the phone's
// P-256 key and auth secret, in the aes128gcm content coding (RFC 8188), so only the
// phone reads them, whichever service carries them. It sends them too: through the push
// relay to Firebase Cloud Messaging, or straight to the endpoint a phone gave, signed with
// the server's own key (package vapid): a UnifiedPush distributor's, or Google's, which
// takes Web Push without a Firebase project.
//
// Everything here is the standard library: crypto/ecdh, crypto/hkdf and AES-GCM.
package webpush

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	saltSize  = 16
	tagSize   = 16
	keySize   = 65 // an uncompressed P-256 point: 0x04, then X and Y
	authSize  = 16
	cekSize   = 16
	nonceSize = 12

	// HeaderSize is the aes128gcm header of a push message: salt, record size, key ID
	// length, and the sender's public key as the key ID.
	HeaderSize = saltSize + 4 + 1 + keySize

	// RecordSize is the record size a push message says: one record, at most 4096 octets.
	RecordSize = 4096

	// Overhead is what sealing adds to the plaintext and its padding: the header, the
	// padding delimiter and the tag.
	Overhead = HeaderSize + 1 + tagSize

	// MaxPlaintext is the most a push message carries, padding included, for a body of
	// 4096 octets, the most push services must take (RFC 8291, 4).
	MaxPlaintext = 4096 - Overhead
)

var (
	ErrTooLong    = errors.New("webpush: the message is longer than one record holds")
	ErrBadKey     = errors.New("webpush: the phone's key is not an uncompressed P-256 point")
	ErrBadAuth    = errors.New("webpush: the phone's auth secret is not 16 octets")
	ErrBadMessage = errors.New("webpush: the message cannot be decrypted")
)

// Encrypt seals plaintext for the phone whose public key is p256dh, 65 octets, and whose
// auth secret is auth, 16 octets: a fresh key pair and salt each time, then pad zero
// octets after the plaintext, so its length says less. What comes back is the body of a
// Web Push request.
func Encrypt(plaintext, p256dh, auth []byte, pad int) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}

	salt := make([]byte, saltSize)
	_, _ = rand.Read(salt) // never fails, as of Go 1.24

	return encrypt(plaintext, p256dh, auth, sender, salt, pad)
}

// encrypt is Encrypt with the sender's key and the salt given, for the RFC's example.
func encrypt(plaintext, p256dh, auth []byte, sender *ecdh.PrivateKey, salt []byte, pad int) ([]byte, error) {
	if pad < 0 || len(plaintext)+pad > MaxPlaintext {
		return nil, ErrTooLong
	}

	ikm, err := pushIKM(sender, p256dh, auth)
	if err != nil {
		return nil, err
	}

	senderPublic := sender.PublicKey().Bytes()

	header := make([]byte, 0, HeaderSize)
	header = append(header, salt...)
	header = binary.BigEndian.AppendUint32(header, RecordSize)
	header = append(header, byte(len(senderPublic)))
	header = append(header, senderPublic...)

	aead, nonce, err := contentKey(ikm, salt)
	if err != nil {
		return nil, err
	}

	// The one record: the plaintext, the last record's delimiter, then the padding.
	record := make([]byte, len(plaintext), len(plaintext)+1+pad+tagSize)
	copy(record, plaintext)
	record = append(record, 2)
	record = append(record, make([]byte, pad)...)

	return aead.Seal(header, nonce, record, nil), nil
}

// pushIKM combines the ECDH secret of the two keys with the auth secret (RFC 8291, 3.4):
// the input keying material of the content coding.
func pushIKM(own *ecdh.PrivateKey, peer, auth []byte) ([]byte, error) {
	if len(auth) != authSize {
		return nil, ErrBadAuth
	}

	if len(peer) != keySize {
		return nil, ErrBadKey
	}

	peerKey, err := ecdh.P256().NewPublicKey(peer)
	if err != nil {
		return nil, ErrBadKey
	}

	secret, err := own.ECDH(peerKey)
	if err != nil {
		return nil, ErrBadKey
	}

	return keyInfoIKM(secret, auth, peer, own.PublicKey().Bytes())
}

// keyInfoIKM is HKDF over the ECDH secret, salted with the auth secret, its info naming
// the phone's key first, then the sender's.
func keyInfoIKM(secret, auth, uaPublic, asPublic []byte) ([]byte, error) {
	info := make([]byte, 0, 14+2*keySize)
	info = append(info, "WebPush: info\x00"...)
	info = append(info, uaPublic...)
	info = append(info, asPublic...)

	return hkdf.Key(sha256.New, secret, auth, string(info), 32)
}

// contentKey derives the content encryption key and the nonce from the input keying
// material and the salt (RFC 8188, 2.2 and 2.3).
func contentKey(ikm, salt []byte) (cipher.AEAD, []byte, error) {
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}

	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", cekSize)
	if err != nil {
		return nil, nil, err
	}

	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", nonceSize)
	if err != nil {
		return nil, nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, nil, err
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}

	return aead, nonce, nil
}

// Decrypt opens a push message as the phone does, with its private key and auth secret:
// for tests, and as the app's reference. It takes one record or more.
func Decrypt(body []byte, phone *ecdh.PrivateKey, auth []byte) ([]byte, error) {
	if len(body) < HeaderSize || int(body[saltSize+4]) != keySize {
		return nil, ErrBadMessage
	}

	senderPublic := body[saltSize+5 : HeaderSize]

	senderKey, err := ecdh.P256().NewPublicKey(senderPublic)
	if err != nil {
		return nil, ErrBadMessage
	}

	secret, err := phone.ECDH(senderKey)
	if err != nil {
		return nil, ErrBadMessage
	}

	if len(auth) != authSize {
		return nil, ErrBadAuth
	}

	ikm, err := keyInfoIKM(secret, auth, phone.PublicKey().Bytes(), senderPublic)
	if err != nil {
		return nil, err
	}

	return decryptContent(body, ikm)
}

// decryptContent opens an aes128gcm body whose input keying material is ikm (RFC 8188).
func decryptContent(body, ikm []byte) ([]byte, error) {
	if len(body) < saltSize+5 {
		return nil, ErrBadMessage
	}

	salt := body[:saltSize]
	rs := binary.BigEndian.Uint32(body[saltSize : saltSize+4])
	idlen := int(body[saltSize+4])

	if rs < tagSize+2 || len(body) < saltSize+5+idlen {
		return nil, ErrBadMessage
	}

	aead, nonce, err := contentKey(ikm, salt)
	if err != nil {
		return nil, err
	}

	records := body[saltSize+5+idlen:]

	var out []byte

	for seq := uint64(0); ; seq++ {
		n := min(len(records), int(rs))
		if n <= tagSize {
			return nil, ErrBadMessage
		}

		plain, err := aead.Open(nil, recordNonce(nonce, seq), records[:n], nil)
		if err != nil {
			return nil, ErrBadMessage
		}

		records = records[n:]
		last := len(records) == 0

		// The delimiter is the last octet that is not zero: 2 ends the last record, 1 any
		// other.
		end := lastNonZero(plain)
		if end < 0 {
			return nil, ErrBadMessage
		}

		if (last && plain[end] != 2) || (!last && plain[end] != 1) {
			return nil, fmt.Errorf("%w: a record's delimiter is %d", ErrBadMessage, plain[end])
		}

		out = append(out, plain[:end]...)

		if last {
			return out, nil
		}
	}
}

func lastNonZero(b []byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] != 0 {
			return i
		}
	}

	return -1
}

// recordNonce is the nonce of record seq: the derived nonce XOR the sequence number.
func recordNonce(nonce []byte, seq uint64) []byte {
	out := bytes.Clone(nonce)

	var s [nonceSize]byte
	binary.BigEndian.PutUint64(s[nonceSize-8:], seq)

	for i := range out {
		out[i] ^= s[i]
	}

	return out
}
