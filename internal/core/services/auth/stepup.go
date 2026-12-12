package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// Step-up signatures. The few actions that raise risk a phone may take (approving a held
// action, turning the kill switch off, switching a workflow on, running one now), it takes
// with a request signed by the key in its hardware keystore, which the phone unlocks only
// after a biometric or screen-lock check. The phone asks for a nonce, signs the request's
// canonical form (StepUpMessage) with ECDSA P-256 and SHA-256, and sends the nonce and
// the signature in the Polythought-Nonce and Polythought-Signature headers. The server
// verifies it against the key the device registered, and burns the nonce, right or
// wrong.

const (
	nonceTTL = time.Minute
	// StepUpLabel is the canonical form's first line: it keeps a signature for this from
	// being taken for one of anything else the key signs.
	StepUpLabel = "polythought-step-up-v1"
	maxNonce    = 128
	maxSigText  = 256
)

// Challenge is a nonce a phone signs one request with, once, until ExpiresAt.
type Challenge struct {
	Nonce     string
	ExpiresAt time.Time
}

// Challenge gives a phone a nonce for its next step-up signature: single use, for a
// minute.
func (s *Service) Challenge(ctx context.Context, p Principal) (Challenge, error) {
	if s.repos.Devices == nil {
		return Challenge{}, errNoDevices
	}

	if !p.FromPhone() {
		return Challenge{}, fmt.Errorf("%w: only a phone signed in with the app signs requests", domain.ErrForbidden)
	}

	if !s.limiter.Allow("challenge:device:" + string(p.DeviceID)) {
		return Challenge{}, domain.ErrRateLimited
	}

	nonce, err := newSecret("")
	if err != nil {
		return Challenge{}, err
	}

	expires := s.now().Add(nonceTTL)

	if err := s.repos.Devices.SaveNonce(ctx, p.DeviceID, hashSecret(nonce), expires); err != nil {
		return Challenge{}, err
	}

	return Challenge{Nonce: nonce, ExpiresAt: expires}, nil
}

// StepUpMessage is what a phone signs to step a request up, byte for byte: five lines
// joined by a line feed (0x0A), with none after the last, all UTF-8:
//
//	polythought-step-up-v1
//	METHOD        the request's method in capitals, such as POST
//	PATH          the request's path with its query, exactly as sent, such as
//	              /api/v1/workflows/0193f2e4-…/activate?reason=rain
//	BODY-SHA256   the SHA-256 of the request's body, its bytes exactly as sent, in
//	              lower-case hex; for no body, the hash of no bytes, e3b0c442…b855
//	NONCE         the nonce from POST /api/v1/devices/challenge, as given
//
// The signature is ECDSA on P-256 with SHA-256 over those bytes (Android's
// "SHA256withECDSA"), ASN.1 DER as Android gives it, or the 64 bytes of r and s, each 32
// bytes big-endian, as WebCrypto gives it; either in standard base64.
func StepUpMessage(method, pathAndQuery string, body []byte, nonce string) string {
	sum := sha256.Sum256(body)

	return strings.Join([]string{StepUpLabel, strings.ToUpper(method), pathAndQuery, hex.EncodeToString(sum[:]), nonce}, "\n")
}

// VerifyStepUp checks a phone's step-up signature of a request: its nonce, which it burns
// whatever comes of it, and its signature against the phone's key. Nil means the request
// may go ahead as the user at a browser would (Principal.SteppedUp).
func (s *Service) VerifyStepUp(ctx context.Context, p Principal, method, pathAndQuery string, body []byte, nonce, signature string) error {
	if s.repos.Devices == nil {
		return errNoDevices
	}

	if !p.FromPhone() {
		return fmt.Errorf("%w: only a phone signed in with the app signs requests", domain.ErrForbidden)
	}

	if nonce == "" || signature == "" {
		return p.NeedStepUp()
	}

	if len(nonce) > maxNonce || len(signature) > maxSigText {
		return fmt.Errorf("%w: the nonce or the signature is too long", domain.ErrStepUpInvalid)
	}

	err := s.repos.Devices.TakeNonce(ctx, p.DeviceID, hashSecret(nonce), s.now())
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: the nonce is not one this phone was given, or it was used or expired: ask for a new one",
			domain.ErrStepUpInvalid)
	}

	if err != nil {
		return err
	}

	d, err := s.repos.Devices.Get(ctx, p.DeviceID)
	if err != nil {
		return err
	}

	key, err := ParseSigningKey(d.SigningKey)
	if err != nil {
		return err
	}

	sig, err := decodeSignature(signature)
	if err != nil {
		return err
	}

	digest := sha256.Sum256([]byte(StepUpMessage(method, pathAndQuery, body, nonce)))
	if !verifySignature(key, digest[:], sig) {
		s.log.Warn(ctx, "Step-up signature refused", "user_id", p.User.ID, "device_id", p.DeviceID, "path", pathAndQuery)
		return fmt.Errorf("%w: the signature does not verify against this phone's key for this request", domain.ErrStepUpInvalid)
	}

	s.log.Info(ctx, "Step-up signature verified", "user_id", p.User.ID, "device_id", p.DeviceID, "method", method, "path", pathAndQuery)

	return nil
}

func decodeSignature(text string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if sig, err := enc.DecodeString(text); err == nil {
			return sig, nil
		}
	}

	return nil, fmt.Errorf("%w: the signature is not standard base64", domain.ErrStepUpInvalid)
}

// verifySignature checks an ECDSA signature of digest, in ASN.1 DER or as r and s.
func verifySignature(key *ecdsa.PublicKey, digest, sig []byte) bool {
	if len(sig) == 64 {
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		if ecdsa.Verify(key, digest, r, s) {
			return true
		}
	}

	return ecdsa.VerifyASN1(key, digest, sig)
}
