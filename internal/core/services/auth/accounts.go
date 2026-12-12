package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

const maxEmailLength = 254

type RegisterInput struct {
	Email      string
	Password   string
	InviteCode string // required in invite mode
	IP         string
}

// Register creates a regular user, honouring the registration mode. While sign-ups verify
// (D173), the account must verify its address before it signs in, and the link is mailed;
// a failed mail leaves the account, to send again (D175). An account of the address that
// never verified is replaced (D174).
func (s *Service) Register(ctx context.Context, in RegisterInput) (Registration, error) {
	if !s.limiter.Allow("register:ip:" + in.IP) {
		return Registration{}, domain.ErrRateLimited
	}

	mode := s.config().Registration

	var invite domain.Invite

	switch mode {
	case domain.RegistrationClosed:
		return Registration{}, domain.ErrRegistrationClosed
	case domain.RegistrationInvite:
		code := strings.TrimSpace(in.InviteCode)
		if code == "" {
			return Registration{}, domain.ErrInvalidInvite
		}

		var err error
		if invite, err = s.repos.Invites.ByCode(ctx, inviteHashes(code), s.now()); err != nil {
			return Registration{}, err
		}
	}

	user, hash, err := s.newUser(in.Email, in.Password, domain.RoleUser)
	if err != nil {
		return Registration{}, err
	}

	// A mailed invite is for its address alone, which the mail proved (D181).
	if invite.Email != "" && !strings.EqualFold(invite.Email, user.Email) {
		return Registration{}, fmt.Errorf("%w: it is for %s", domain.ErrInvalidInvite, invite.Email)
	}

	mustVerify := s.verifying() && invite.Email == ""
	if !mustVerify {
		user.EmailVerifiedAt = user.CreatedAt
	}

	err = s.repos.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.replaceUnverified(ctx, user.Email); err != nil {
			return err
		}

		if err := s.repos.Users.Create(ctx, user, hash); err != nil {
			return err
		}

		if mode != domain.RegistrationInvite {
			return nil
		}

		return s.repos.Invites.Consume(ctx, invite.ID, user.ID, user.CreatedAt)
	})
	if err != nil {
		return Registration{}, err
	}

	s.log.Info(ctx, "User registered", "user_id", user.ID, "ip", in.IP, "must_verify", mustVerify)

	out := Registration{User: user, MustVerify: mustVerify}
	if mustVerify {
		out.Sent = s.sendVerification(ctx, user) == nil
	}

	return out, nil
}

// CreateUser lets an admin add an account in any registration mode.
func (s *Service) CreateUser(ctx context.Context, actor Principal, email, password string, role domain.Role) (domain.User, error) {
	if !actor.User.IsAdmin() {
		return domain.User{}, domain.ErrForbidden
	}

	// A token or an agent invites, unless the instance lets it set passwords (D410); it
	// makes admins of no one at once, the role change its own, to confirm.
	if !actor.Itself() {
		switch {
		case !s.config().AgentPasswords:
			return domain.User{}, fmt.Errorf("%w: agents and tokens invite people here, rather than set their passwords: "+
				"an admin can let them on the Config page, Agents over MCP", domain.ErrForbidden)
		case role == domain.RoleAdmin:
			return domain.User{}, fmt.Errorf("%w: create them as a user, then make them an admin", domain.ErrInvalidInput)
		}
	}

	return s.createUser(ctx, email, password, role)
}

// FindUser is the account of an email, for an admin's agent, which sees no list of them
// (D410).
func (s *Service) FindUser(ctx context.Context, actor Principal, email string) (domain.User, error) {
	if !actor.User.IsAdmin() {
		return domain.User{}, domain.ErrForbidden
	}

	email, err := validateEmail(email)
	if err != nil {
		return domain.User{}, err
	}

	u, _, err := s.repos.Users.ByEmail(ctx, email)

	return u, err
}

// BootstrapAdmin creates an admin without an acting user. It is for operators: the
// `admin create` command and the first-start environment variables.
func (s *Service) BootstrapAdmin(ctx context.Context, email, password string) (domain.User, error) {
	return s.createUser(ctx, email, password, domain.RoleAdmin)
}

// EnsureAdmin creates an admin from email and password unless an active admin exists.
// It reports whether it created one.
func (s *Service) EnsureAdmin(ctx context.Context, email, password string) (bool, error) {
	admins, err := s.repos.Users.CountActiveAdmins(ctx)
	if err != nil {
		return false, err
	}

	if admins > 0 {
		return false, nil
	}

	if _, err := s.BootstrapAdmin(ctx, email, password); err != nil {
		return false, err
	}

	return true, nil
}

func (s *Service) createUser(ctx context.Context, email, password string, role domain.Role) (domain.User, error) {
	if !role.Valid() {
		return domain.User{}, fmt.Errorf("%w: role %q", domain.ErrInvalidInput, role)
	}

	user, hash, err := s.newUser(email, password, role)
	if err != nil {
		return domain.User{}, err
	}

	user.EmailVerifiedAt = user.CreatedAt // an admin's word for it (D167)

	if err := s.repos.Users.Create(ctx, user, hash); err != nil {
		return domain.User{}, err
	}

	s.log.Info(ctx, "User created", "user_id", user.ID, "role", role)

	return user, nil
}

func (s *Service) newUser(email, password string, role domain.Role) (domain.User, string, error) {
	email, err := validateEmail(email)
	if err != nil {
		return domain.User{}, "", err
	}

	if err := s.validatePassword(password); err != nil {
		return domain.User{}, "", err
	}

	hash, err := s.hasher.Hash(password)
	if err != nil {
		return domain.User{}, "", err
	}

	now := s.now()

	return domain.User{
		ID:        domain.UserID(newID()),
		Email:     email,
		Role:      role,
		CreatedAt: now,
		UpdatedAt: now,
	}, hash, nil
}

// ChangePassword needs the current password and signs out every other session.
// It is only allowed from a browser session, not with an API token.
func (s *Service) ChangePassword(ctx context.Context, p Principal, current, next string) error {
	if !p.ViaSession() {
		return domain.ErrForbidden
	}

	if !s.limiter.Allow("password:user:" + string(p.User.ID)) {
		return domain.ErrRateLimited
	}

	hash, err := s.repos.Users.PasswordHash(ctx, p.User.ID)
	if err != nil {
		return err
	}

	ok, _, err := s.hasher.Verify(current, hash)
	if err != nil {
		return err
	}

	if !ok {
		return domain.ErrInvalidCredentials
	}

	if err := s.validatePassword(next); err != nil {
		return err
	}

	newHash, err := s.hasher.Hash(next)
	if err != nil {
		return err
	}

	if err := s.repos.Users.SetPasswordHash(ctx, p.User.ID, newHash, s.now()); err != nil {
		return err
	}

	if err := s.repos.Sessions.DeleteForUser(ctx, p.User.ID, p.SessionID); err != nil {
		return err
	}

	// Its phones too: each signs in again with the new password, or a new pairing code.
	if err := s.revokeAllDevices(ctx, p.User.ID); err != nil {
		return err
	}

	s.log.Info(ctx, "Password changed", "user_id", p.User.ID)
	s.tellPasswordChanged(ctx, p.User, s.now())

	return nil
}

func validateEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)

	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > maxEmailLength {
		return "", domain.ErrInvalidEmail
	}

	return email, nil
}

func (s *Service) validatePassword(password string) error {
	n := utf8.RuneCountInString(password)
	least := s.config().MinPasswordLength

	switch {
	case n < least:
		return fmt.Errorf("%w: at least %d characters", domain.ErrWeakPassword, least)
	case len(password) > maxPasswordLength:
		return fmt.Errorf("%w: at most %d bytes", domain.ErrWeakPassword, maxPasswordLength)
	case strings.TrimSpace(password) == "":
		return fmt.Errorf("%w: blank", domain.ErrWeakPassword)
	}

	return nil
}

// logIgnored records a failure the caller should not see, such as a rehash that could
// not be saved after a successful login.
func (s *Service) logIgnored(ctx context.Context, msg string, err error, args ...any) {
	if err != nil && !errors.Is(err, context.Canceled) {
		s.log.Warn(ctx, msg, append(args, logging.Err(err))...)
	}
}
