package domain_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

func TestPushTargetValidate(t *testing.T) {
	t.Parallel()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	good := domain.PushTarget{
		DeviceID: "dev-1", UserID: "alice", Kind: domain.PushFCM, Address: "fGx1:APA91b_token-x" + strings.Repeat("a", 13),
		P256DH: key.PublicKey().Bytes(), Auth: bytes.Repeat([]byte{1}, 16),
	}
	require.NoError(t, good.Validate())

	endpoint := good
	endpoint.Kind, endpoint.Address = domain.PushUnifiedPush, "https://ntfy.example/upAbc?up=1"
	require.NoError(t, endpoint.Validate())

	endpoint.Address = "HTTPS://ntfy.example/upAbc"
	require.NoError(t, endpoint.Validate(), "the scheme in any case")

	for name, change := range map[string]func(*domain.PushTarget){
		"no device":            func(p *domain.PushTarget) { p.DeviceID = " " },
		"another kind":         func(p *domain.PushTarget) { p.Kind = "apns" },
		"a token with a space": func(p *domain.PushTarget) { p.Address = "a token" + strings.Repeat("a", 32) },
		"a token too short":    func(p *domain.PushTarget) { p.Address = strings.Repeat("a", 31) },
		"a token too long":     func(p *domain.PushTarget) { p.Address = strings.Repeat("a", 2049) },
		"an endpoint in ftp": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "ftp://ntfy.example/up"
		},
		"an endpoint in http": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "http://ntfy.example/up"
		},
		"an endpoint signing in": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "https://user:pw@ntfy.example/up"
		},
		"an endpoint with a user only": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "https://user@ntfy.example/up"
		},
		"an endpoint with no host": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "https:///up"
		},
		"an endpoint with a fragment": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "https://ntfy.example/up#x"
		},
		"an endpoint too long": func(p *domain.PushTarget) {
			p.Kind, p.Address = domain.PushUnifiedPush, "https://ntfy.example/"+strings.Repeat("a", 2048)
		},
		"a compressed key": func(p *domain.PushTarget) { p.P256DH = append([]byte{2}, p.P256DH[1:33]...) },
		"a key off the curve": func(p *domain.PushTarget) {
			p.P256DH = bytes.Clone(p.P256DH)
			p.P256DH[64] ^= 1
		},
		"a short auth secret": func(p *domain.PushTarget) { p.Auth = p.Auth[:8] },
	} {
		target := good
		change(&target)

		err := target.Validate()
		require.ErrorIs(t, err, domain.ErrInvalidInput, name)
		assert.NotEmpty(t, err.Error(), name)
		assert.NotContains(t, err.Error(), "ntfy.example", "%s: the endpoint is never said back", name)
	}
}

func TestPushLater(t *testing.T) {
	t.Parallel()

	cause := assert.AnError
	err := error(&domain.PushLater{Err: cause})

	require.ErrorIs(t, err, cause)
	assert.Equal(t, "push failed for now: "+cause.Error(), err.Error())
}
