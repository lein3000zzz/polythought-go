package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// Phones signed in with the companion app, as devices with tokens of their own.

// The headers a phone steps a request up with (auth.StepUpMessage).
const (
	headerNonce     = "Polythought-Nonce"
	headerSignature = "Polythought-Signature"

	// stepUpRefusedKey keeps why a phone's signature was refused on a route that may go
	// ahead unsigned, for the handler to say so where the request needs it.
	stepUpRefusedKey = "step_up_refused"
)

// deviceEndpoints sign phones in: nobody is signed in yet, and they take no cookie and
// set none, so neither the session nor the origin check applies.
var deviceEndpoints = map[string]bool{
	"/api/v1/devices/login":   true,
	"/api/v1/devices/pair":    true,
	"/api/v1/devices/refresh": true,
}

// deviceDTO is a phone signed in to your account.
type deviceDTO struct {
	ID string `json:"id"`
	// Name is what the phone calls itself, such as Pixel 9.
	Name       string    `json:"name"`
	Platform   string    `json:"platform" enums:"android,ios"`
	CreatedAt  time.Time `json:"createdAt" format:"date-time"`
	LastSeenAt time.Time `json:"lastSeenAt" format:"date-time"`
	// Current says it is the phone asking.
	Current bool `json:"current"`
	// Push is how it takes alerts: off until the app turns them on; fcm through Firebase
	// Cloud Messaging and the push relay; unifiedpush through a distributor app, such as
	// ntfy. Its token or endpoint is never shown.
	Push string `json:"push" enums:"off,fcm,unifiedpush"`
} // @name Device

type deviceList struct {
	Devices []deviceDTO `json:"devices"`
} // @name DeviceList

// pushOff is a device that takes no alerts.
const pushOff = "off"

func toDeviceDTO(d domain.Device, p auth.Principal) deviceDTO {
	push := string(d.Push)
	if push == "" {
		push = pushOff
	}

	return deviceDTO{
		ID: string(d.ID), Name: d.Name, Platform: string(d.Platform), CreatedAt: d.CreatedAt, LastSeenAt: d.LastSeenAt,
		Current: p.FromPhone() && p.DeviceID == d.ID, Push: push,
	}
}

// pushTargetRequest is where a phone takes alerts, as Web Push encryption seals them for
// it.
type pushTargetRequest struct {
	Kind string `json:"kind" enums:"fcm,unifiedpush"`
	// Token is the app's FCM registration token, for fcm.
	Token string `json:"token,omitempty" validate:"optional"`
	// Endpoint is the UnifiedPush endpoint the distributor gave, for unifiedpush: an https
	// URL of at most 2048 characters, with no user or password in it.
	Endpoint string `json:"endpoint,omitempty" validate:"optional"`
	// P256DH is the phone's public key for alerts, an uncompressed P-256 point of 65
	// bytes, in base64url, as Web Push gives it.
	P256DH string `json:"p256dh"`
	// Auth is its auth secret, 16 bytes, in base64url.
	Auth string `json:"auth"`
} // @name PushTargetRequest

// pushSetupDTO is what a phone needs to turn its alerts on.
type pushSetupDTO struct {
	// Enabled says whether an admin lets alerts go to phones.
	Enabled bool `json:"enabled"`
	// VAPIDPublicKey is the server's public key for Web Push (RFC 8292), an uncompressed
	// P-256 point in base64url, 87 characters. The phone subscribes to its push service with
	// it, and again once it changes.
	VAPIDPublicKey string `json:"vapidPublicKey"`
} // @name PushSetup

// toPushTarget reads a phone's request: the address of its kind, and its key and secret
// decoded. What the address and keys must be, the service checks.
func (r pushTargetRequest) toPushTarget() (domain.PushTarget, error) {
	problems := domain.ValidationError{Base: domain.ErrInvalidInput}
	t := domain.PushTarget{Kind: domain.PushKind(r.Kind)}

	switch t.Kind {
	case domain.PushFCM:
		t.Address = r.Token

		if r.Endpoint != "" {
			problems.Add(domain.Problem{Param: "endpoint", Message: "is for unifiedpush; fcm gives a token"})
		}
	case domain.PushUnifiedPush:
		t.Address = r.Endpoint

		if r.Token != "" {
			problems.Add(domain.Problem{Param: "token", Message: "is for fcm; unifiedpush gives an endpoint"})
		}
	}

	var err error

	if t.P256DH, err = base64URL(r.P256DH); err != nil {
		problems.Add(domain.Problem{Param: "p256dh", Message: "is not base64url"})
	}

	if t.Auth, err = base64URL(r.Auth); err != nil {
		problems.Add(domain.Problem{Param: "auth", Message: "is not base64url"})
	}

	return t, problems.Err()
}

// base64URL decodes base64url, with its padding or without, as Web Push keys come.
func base64URL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// deviceLoginRequest signs a phone in by email and password.
type deviceLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// Name is what the phone calls itself, such as Pixel 9: at most 64 characters.
	Name     string `json:"name"`
	Platform string `json:"platform" enums:"android,ios"`
	// SigningKey is the phone's ECDSA P-256 public key from its hardware keystore, SPKI
	// DER in standard base64: what its step-up signatures are verified against. The app
	// makes a key for each account it signs in to, and never registers one key twice.
	SigningKey string `json:"signingKey"`
} // @name DeviceLoginRequest

// devicePairRequest signs a phone in by a pairing code a browser showed.
type devicePairRequest struct {
	// Code is the pairing code: any case, with or without its dashes.
	Code       string `json:"code"`
	Name       string `json:"name"`
	Platform   string `json:"platform" enums:"android,ios"`
	SigningKey string `json:"signingKey"`
} // @name DevicePairRequest

type deviceRefreshRequest struct {
	RefreshToken string `json:"refreshToken"`
} // @name DeviceRefreshRequest

// deviceTokensDTO is a phone and its tokens. The refresh token works once: each refresh
// gives a new one, and one used twice signs the phone out, but for a phone that lost the
// answer and asks again soon (refreshDevice).
type deviceTokensDTO struct {
	Device deviceDTO `json:"device"`
	// AccessToken goes with each request: Authorization: Bearer pd_...
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	TokenType    string `json:"tokenType" enums:"Bearer"`
	// ExpiresIn is how many seconds the access token works.
	ExpiresIn int `json:"expiresIn"`
} // @name DeviceTokens

func toDeviceTokensDTO(t auth.DeviceTokens) deviceTokensDTO {
	return deviceTokensDTO{
		Device:      toDeviceDTO(t.Device, auth.Principal{DeviceID: t.Device.ID}),
		AccessToken: t.Access, RefreshToken: t.Refresh, TokenType: "Bearer", ExpiresIn: int(t.ExpiresIn.Seconds()),
	}
}

// pairingDTO is a code that signs one phone in to your account, once, until ExpiresAt.
type pairingDTO struct {
	// Code is what to type in the app, in groups of four.
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt" format:"date-time"`
	// Server is this server's address, to type in the app with the code.
	Server string `json:"server"`
	// QR is what the QR code says: polythought://pair?server=<address>&code=<code>.
	QR string `json:"qr"`
} // @name Pairing

type challengeDTO struct {
	// Nonce is signed into one request, once, before ExpiresAt.
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expiresAt" format:"date-time"`
} // @name StepUpChallenge

// deviceLogin signs a phone in by the account's email and password.
//
//	@Summary		Sign a phone in
//	@Description	The companion app's sign-in, by the rules and limits of the browser's: verified and enabled accounts only. It sets no cookie: the phone gets tokens of its own. A new phone is refused once the account has as many as the server allows. The owner is told of each new phone.
//	@ID				deviceLogin
//	@Tags			devices
//	@Param			body	body		deviceLoginRequest	true	"Credentials and the phone"
//	@Success		200		{object}	deviceTokensDTO
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"invalid_credentials"
//	@Failure		403		{object}	errorBody	"user_disabled, or email_not_verified"
//	@Failure		409		{object}	errorBody	"device_limit"
//	@Failure		429		{object}	errorBody	"rate_limited"
//	@Router			/devices/login [post]
func (s *Server) deviceLogin(ctx context.Context, c *app.RequestContext) {
	var req deviceLoginRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	t, err := s.auth.DeviceLogin(ctx, auth.DeviceLoginInput{
		Email: req.Email, Password: req.Password,
		DeviceInput: auth.DeviceInput{Name: req.Name, Platform: domain.DevicePlatform(req.Platform), SigningKey: req.SigningKey, IP: c.ClientIP()},
	})
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toDeviceTokensDTO(t))
}

// pairDevice signs a phone in by a pairing code, which it uses up.
//
//	@Summary	Pair a phone
//	@ID			pairDevice
//	@Tags		devices
//	@Param		body	body		devicePairRequest	true	"The code and the phone"
//	@Success	200		{object}	deviceTokensDTO
//	@Failure	400		{object}	errorBody	"invalid_input, or invalid_pairing_code: wrong, used or expired"
//	@Failure	403		{object}	errorBody	"user_disabled"
//	@Failure	409		{object}	errorBody	"device_limit"
//	@Failure	429		{object}	errorBody	"rate_limited"
//	@Router		/devices/pair [post]
func (s *Server) pairDevice(ctx context.Context, c *app.RequestContext) {
	var req devicePairRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	t, err := s.auth.Pair(ctx, auth.PairInput{
		Code:        req.Code,
		DeviceInput: auth.DeviceInput{Name: req.Name, Platform: domain.DevicePlatform(req.Platform), SigningKey: req.SigningKey, IP: c.ClientIP()},
	})
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toDeviceTokensDTO(t))
}

// refreshDevice gives a phone new tokens for its refresh token, which works once.
//
//	@Summary		Refresh a phone's tokens
//	@Description	The refresh token works once: the answer has a new one. A phone that never had the answer may send the same token again within a minute of its first use, while none of the tokens it gave was used: the new answer replaces them. Any other second use, or a use of a token so replaced, signs the phone out, as one of the two was a copy. A phone stays signed in while it refreshes within the server's window, 30 days unless an admin set another.
//	@ID				refreshDevice
//	@Tags			devices
//	@Param			body	body		deviceRefreshRequest	true	"The refresh token"
//	@Success		200		{object}	deviceTokensDTO
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated: used, expired or signed out; sign in again"
//	@Failure		429		{object}	errorBody	"rate_limited: the refresh token is left unused; try again later"
//	@Router			/devices/refresh [post]
func (s *Server) refreshDevice(ctx context.Context, c *app.RequestContext) {
	var req deviceRefreshRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	t, err := s.auth.RefreshDevice(ctx, strings.TrimSpace(req.RefreshToken), c.ClientIP())
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toDeviceTokensDTO(t))
}

// deviceChallenge gives a phone a nonce to sign its next step-up request with.
//
//	@Summary		A nonce for a step-up signature
//	@Description	Single use, for a minute. The phone signs, with the key it registered, six lines joined by a line feed (0x0A), with none after the last: polythought-step-up-v1; the server's origin, from the address the app reaches it at, as scheme://host with :port only when it is not the scheme's default, in lower case, with no path or slash at the end (such as https://polythought.example.com); the request's method in capitals; its path with its query exactly as sent; the SHA-256 of its body bytes in lower-case hex (of no bytes for no body); this nonce. ECDSA P-256 with SHA-256; the signature in ASN.1 DER, or as the 64 bytes of r and s, in standard base64. It sends the request with the headers Polythought-Nonce and Polythought-Signature. The nonce is burnt whether or not the signature verifies.
//	@ID				deviceChallenge
//	@Tags			devices
//	@Success		200	{object}	challengeDTO
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden: not a phone"
//	@Failure		429	{object}	errorBody	"rate_limited"
//	@Security		DeviceToken
//	@Router			/devices/challenge [post]
func (s *Server) deviceChallenge(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	ch, err := s.auth.Challenge(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, challengeDTO{Nonce: ch.Nonce, ExpiresAt: ch.ExpiresAt})
}

// listDevices is your phones signed in, the newest first.
//
//	@Summary	Your phones
//	@ID			listDevices
//	@Tags		devices
//	@Success	200	{object}	deviceList
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: a token"
//	@Security	SessionCookie
//	@Security	DeviceToken
//	@Router		/me/devices [get]
func (s *Server) listDevices(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	list, err := s.auth.ListDevices(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := deviceList{Devices: make([]deviceDTO, len(list))}
	for i, d := range list {
		out.Devices[i] = toDeviceDTO(d, p)
	}

	c.JSON(http.StatusOK, out)
}

// revokeDevice signs a phone out, its tokens ending at once: any of yours at a browser, or
// the phone itself.
//
//	@Summary	Sign a phone out
//	@ID			revokeDevice
//	@Tags		devices
//	@Param		id	path	string	true	"Device ID"
//	@Success	204
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: another phone, or a token"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	DeviceToken
//	@Router		/me/devices/{id} [delete]
func (s *Server) revokeDevice(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	if err := s.auth.RevokeDevice(ctx, p, domain.DeviceID(c.Param("id"))); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// devicePush tells the phone how to take alerts from this server.
//
//	@Summary		How this phone turns alerts on
//	@Description	Only the phone itself, with its own token. The phone subscribes to its push service, Google's or a UnifiedPush distributor, with the server's public key, then registers the endpoint it was given. The service takes pushes to it from this server alone. The key stays the same unless an admin clears it: the phone then subscribes again.
//	@ID				getDevicePush
//	@Tags			devices
//	@Param			id	path		string	true	"Device ID: the phone's own"
//	@Success		200	{object}	pushSetupDTO
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden: not this phone"
//	@Security		DeviceToken
//	@Router			/me/devices/{id}/push [get]
func (s *Server) devicePush(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	setup, err := s.notifications.PushSetup(ctx, p, domain.DeviceID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, pushSetupDTO{Enabled: setup.Enabled, VAPIDPublicKey: setup.PublicKey})
}

// setDevicePush registers where the phone takes alerts, replacing what it registered
// before.
//
//	@Summary		Turn alerts on for this phone
//	@Description	Only the phone itself, with its own token: never a browser, an API token or another phone. One target for each phone: an FCM token, sent to through the push relay, or a UnifiedPush endpoint, sent to straight. Each alert is sealed with Web Push encryption (RFC 8291, aes128gcm) to p256dh and auth. Where an endpoint points is checked again as each alert goes. The phone registers again whenever its token or endpoint changes. Revoking the phone drops its target.
//	@ID				setDevicePush
//	@Tags			devices
//	@Param			id		path	string				true	"Device ID: the phone's own"
//	@Param			body	body	pushTargetRequest	true	"Where the phone takes alerts"
//	@Success		204
//	@Failure		400	{object}	errorBody	"invalid_input"
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden: not this phone"
//	@Failure		404	{object}	errorBody	"not_found: signed out"
//	@Security		DeviceToken
//	@Router			/me/devices/{id}/push [put]
func (s *Server) setDevicePush(ctx context.Context, c *app.RequestContext) {
	var req pushTargetRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	t, err := req.toPushTarget()
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	if err := s.notifications.RegisterPush(ctx, p, domain.DeviceID(c.Param("id")), t); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// removeDevicePush stops alerts to the phone.
//
//	@Summary		Turn alerts off for this phone
//	@Description	Only the phone itself, with its own token. A phone that takes none already is no error.
//	@ID				removeDevicePush
//	@Tags			devices
//	@Param			id	path	string	true	"Device ID: the phone's own"
//	@Success		204
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden: not this phone"
//	@Security		DeviceToken
//	@Router			/me/devices/{id}/push [delete]
func (s *Server) removeDevicePush(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	if err := s.notifications.UnregisterPush(ctx, p, domain.DeviceID(c.Param("id"))); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// testDevicePush sends a test alert to one of your phones.
//
//	@Summary		Send a test alert to a phone
//	@Description	At a browser to any of your phones that take alerts, or from a phone to itself. It is sent at once and never tried again: 204 says the phone's push service took it, which FCM, the relay or the endpoint does before the phone has it. A phone takes 3 at once, then one a minute.
//	@ID				testDevicePush
//	@Tags			devices
//	@Param			id	path	string	true	"Device ID"
//	@Success		204
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden: another phone, or a token; push_off: an admin turned alerts to phones off"
//	@Failure		404	{object}	errorBody	"not_found: no phone of yours takes alerts by this ID"
//	@Failure		429	{object}	errorBody	"rate_limited"
//	@Failure		502	{object}	errorBody	"push_failed: the message says why"
//	@Security		SessionCookie
//	@Security		DeviceToken
//	@Router			/me/devices/{id}/push/test [post]
func (s *Server) testDevicePush(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	if err := s.notifications.TestPush(ctx, p, domain.DeviceID(c.Param("id"))); err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// createPairing makes a code that signs one phone in to your account, at a browser only.
//
//	@Summary	Connect a phone
//	@ID			createPairing
//	@Tags		devices
//	@Success	201	{object}	pairingDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: not at a browser"
//	@Security	SessionCookie
//	@Router		/me/devices/pairing [post]
func (s *Server) createPairing(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	pairing, err := s.auth.CreatePairing(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	server := strings.TrimRight(s.publicURL, "/")

	c.JSON(http.StatusCreated, pairingDTO{
		Code: groupCode(pairing.Code), ExpiresAt: pairing.ExpiresAt, Server: server,
		QR: "polythought://pair?server=" + url.QueryEscape(server) + "&code=" + url.QueryEscape(pairing.Code),
	})
}

// groupCode writes a code in groups of four, to read and type.
func groupCode(code string) string {
	var b strings.Builder

	for i, r := range code {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}

		b.WriteRune(r)
	}

	return b.String()
}

// What a phone signed in with the companion app may do on each route of /api/v1. It reads
// as the user, and does what lowers risk; of what raises risk, it takes four actions only,
// signed with the key in its keystore. Everything else is done at a browser.
type phoneAccess int

const (
	phoneRefused phoneAccess = iota // at a browser, or with a token: never from a phone
	phoneAllowed                    // reads, and what lowers risk
	phoneSigned                     // raises risk: only with a step-up signature
	phoneMaySign                    // the kill switch: on lowers risk, signed or not; off needs the signature, which the service asks for
)

// phoneRoutes are the routes of /api/v1 that are not reads a phone may make, or reads it
// may not. A route missing here that changes something is refused; a read missing here is
// allowed, but the admin's.
var phoneRoutes = map[string]phoneAccess{
	// The phone's own.
	"POST /api/v1/devices/challenge":        phoneAllowed,
	"DELETE /api/v1/me/devices/:id":         phoneAllowed, // itself, signing out: the service refuses another
	"GET /api/v1/me/devices/:id/push":       phoneAllowed,
	"PUT /api/v1/me/devices/:id/push":       phoneAllowed, // its own alerts, as the service holds it to
	"DELETE /api/v1/me/devices/:id/push":    phoneAllowed,
	"POST /api/v1/me/devices/:id/push/test": phoneAllowed,

	// What lowers risk.
	"POST /api/v1/workflows/:id/deactivate":             phoneAllowed,
	"POST /api/v1/me/confirmations/:id/refuse":          phoneAllowed,
	"POST /api/v1/workflows/:id/orders/:order/cancel":   phoneAllowed,
	"POST /api/v1/workflows/:id/backtests/:bid/cancel":  phoneAllowed,
	"POST /api/v1/workflows/:id/executions/:eid/cancel": phoneAllowed,
	"PUT /api/v1/me/kill-switch":                        phoneMaySign,

	// The four actions that raise risk a phone may take, signed. Switching on and running
	// are signed whatever the workflow trades.
	"POST /api/v1/me/confirmations/:id/confirm": phoneSigned,
	"POST /api/v1/workflows/:id/activate":       phoneSigned,
	"POST /api/v1/workflows/:id/run":            phoneSigned,

	// Reads a phone may not make.
	"GET /api/v1/credentials/:id/models":    phoneRefused, // it sends a stored key out, as a test does
	"GET /api/v1/workflows/:id/hooks/:node": phoneRefused, // a secret address that starts the workflow
}

// phoneAccessOf is what a phone may do on a route.
func phoneAccessOf(method, route string) phoneAccess {
	if strings.HasPrefix(route, "/api/v1/admin/") {
		return phoneRefused
	}

	if a, ok := phoneRoutes[method+" "+route]; ok {
		return a
	}

	if method == http.MethodGet || method == http.MethodHead {
		return phoneAllowed
	}

	return phoneRefused
}

// checkPhone holds a phone to phoneRoutes, and checks the step-up signature of a request
// to a route that takes one: verified, the request goes ahead as the user at a browser
// would (auth.Principal.SteppedUp). Only routes that take a signature look at one.
// Refused on a route a phone may take unsigned, the request goes ahead unsigned
// (stepUpRefused).
func (s *Server) checkPhone(ctx context.Context, c *app.RequestContext) {
	p, ok := principal(c)
	route := c.FullPath()

	if !ok || !p.FromPhone() || !strings.HasPrefix(route, "/api/v1/") {
		c.Next(ctx)
		return
	}

	access := phoneAccessOf(string(c.Method()), route)

	if access == phoneRefused {
		s.fail(ctx, c, domain.ErrBrowserOnly)
		c.Abort()

		return
	}

	if access == phoneSigned || access == phoneMaySign {
		nonce, signature := string(c.GetHeader(headerNonce)), string(c.GetHeader(headerSignature))

		switch {
		case nonce != "" || signature != "":
			err := s.auth.VerifyStepUp(ctx, p, string(c.Method()), string(c.Request.Header.RequestURI()), c.Request.Body(), nonce, signature)

			switch {
			case err == nil:
				p.SteppedUp = true
				c.Set(principalKey, p)
			case access == phoneMaySign:
				// What lowers risk goes ahead whatever came of a signature it needs none
				// for, such as one whose nonce expired: unsigned, and the handler says
				// why where it needs it.
				c.Set(stepUpRefusedKey, err)
			default:
				s.fail(ctx, c, err)
				c.Abort()

				return
			}
		case access == phoneSigned:
			s.fail(ctx, c, p.NeedStepUp())
			c.Abort()

			return
		}
	}

	c.Next(ctx)
}

// stepUpRefused is why a phone's signature was refused on a route that went ahead
// unsigned, if it was.
func stepUpRefused(c *app.RequestContext) error {
	if v, ok := c.Get(stepUpRefusedKey); ok {
		if err, ok := v.(error); ok {
			return err
		}
	}

	return nil
}
