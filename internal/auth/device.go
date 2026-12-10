package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The CLI signs in the way RFC 8628 (the OAuth device grant) describes: it
// asks for a pair of codes, shows the person the short one, and polls with
// the long one until the person has approved the short one in a browser
// where they are signed in.

const (
	// deviceLifetime is how long a started sign-in can be approved.
	deviceLifetime = 10 * time.Minute
	// DefaultDeviceInterval is how often the CLI may poll.
	DefaultDeviceInterval = 5 * time.Second
	// maxPendingDevices bounds the sign-ins waiting for approval. Starting
	// one needs no sign-in, so the table must not grow without limit.
	maxPendingDevices = 1000
	// maxClientName bounds what the CLI calls its machine.
	maxClientName = 64

	// userCodeAlphabet has no vowels, so a code never spells a word, and no
	// characters that look alike.
	userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"
	userCodeLen      = 8

	deviceLimiterPrefix = "device|"
	// maxDeviceStarts is how many sign-ins one address may start within
	// the limiter's window. It is well above what a person or a build
	// machine does, and far below maxPendingDevices, so one client cannot
	// use up the table for everyone.
	maxDeviceStarts          = 20
	deviceStartLimiterPrefix = "device-start|"
)

// DeviceError is an RFC 8628 error code, sent to the CLI as it is.
type DeviceError string

func (e DeviceError) Error() string { return string(e) }

// What polling can answer besides a token.
const (
	ErrAuthorizationPending = DeviceError("authorization_pending")
	ErrSlowDown             = DeviceError("slow_down")
	ErrAccessDenied         = DeviceError("access_denied")
	ErrExpiredToken         = DeviceError("expired_token")
)

// Errors for the person approving.
const (
	// ErrUnknownUserCode covers a mistyped, expired, and already used code.
	ErrUnknownUserCode = UserError("That code is not waiting for approval. Check it, or run `toolrack login` again.")
	// ErrDeviceBusy means too many sign-ins are waiting.
	ErrDeviceBusy = UserError("Too many sign-ins are waiting for approval. Try again in a few minutes.")
)

// DeviceStart is what the CLI gets when it starts a sign-in.
type DeviceStart struct {
	// DeviceCode is the CLI's secret for polling.
	DeviceCode string
	// UserCode is what the person types or confirms, such as BCDF-GHJK.
	UserCode  string
	ExpiresIn time.Duration
	Interval  time.Duration
}

// NormalizeUserCode returns code as it is stored: upper-case letters only.
func NormalizeUserCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if strings.ContainsRune(userCodeAlphabet, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FormatUserCode returns a normalized code as a person reads it: XXXX-XXXX.
func FormatUserCode(code string) string {
	if len(code) != userCodeLen {
		return code
	}
	return code[:userCodeLen/2] + "-" + code[userCodeLen/2:]
}

func newUserCode() (string, error) {
	b := make([]byte, userCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// 240 is the largest multiple of the alphabet's size that fits a byte,
	// so every letter is equally likely.
	for i := range b {
		for b[i] >= 240 {
			var one [1]byte
			if _, err := rand.Read(one[:]); err != nil {
				return "", err
			}
			b[i] = one[0]
		}
		b[i] = userCodeAlphabet[int(b[i])%len(userCodeAlphabet)]
	}
	return string(b), nil
}

// cleanShown keeps what is printable of a text the approver will be shown:
// the name a client gave for itself, or the address it called from.
func cleanShown(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if r >= 0x20 && r != 0x7f && b.Len() < maxClientName {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// StartDevice begins a CLI sign-in. It needs no sign-in itself, so it is
// limited per client address: remoteAddr, as ClientAddr gives it.
func (s *Service) StartDevice(ctx context.Context, clientName, remoteAddr string) (DeviceStart, error) {
	key := deviceStartLimiterPrefix + remoteAddr
	if !s.limiter.allowN(key, maxDeviceStarts) {
		s.log.Warn("CLI sign-in refused: too many started from one address", "remote", remoteAddr)
		return DeviceStart{}, ErrThrottled
	}
	s.limiter.fail(key)
	device, err := newSecret(32)
	if err != nil {
		return DeviceStart{}, err
	}
	user, err := newUserCode()
	if err != nil {
		return DeviceStart{}, err
	}
	now := s.clock.Now()
	if _, err := s.pool.Exec(ctx, `DELETE FROM toolrack.device_codes WHERE expires_at < $1`, now); err != nil {
		return DeviceStart{}, err
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO toolrack.device_codes (device_hash, user_code_hash, client_name, remote_addr, created_at, expires_at)
		SELECT $1, $2, $3, $4, $5, $6 WHERE (SELECT count(*) FROM toolrack.device_codes) < $7`,
		digest(device), digest(user), cleanShown(clientName), cleanShown(remoteAddr), now, now.Add(deviceLifetime), maxPendingDevices)
	if err != nil {
		return DeviceStart{}, err
	}
	if tag.RowsAffected() == 0 {
		s.log.Warn("CLI sign-in refused: too many are waiting")
		return DeviceStart{}, ErrDeviceBusy
	}
	return DeviceStart{DeviceCode: device, UserCode: FormatUserCode(user), ExpiresIn: deviceLifetime, Interval: s.deviceInterval}, nil
}

// PendingDevice describes a CLI sign-in to the person asked to approve it.
type PendingDevice struct {
	UserCode   string
	ClientName string
	// Age is how long ago the sign-in was started, and RemoteAddr the
	// network address it was started from. They are toolrack's own
	// observations, unlike ClientName, which the requester chose.
	Age        time.Duration
	RemoteAddr string
}

// LookupDevice finds a sign-in waiting for approval by its user code. A
// person who keeps entering wrong codes is throttled, so codes cannot be
// guessed from a signed-in browser.
func (s *Service) LookupDevice(ctx context.Context, userID int64, userCode string) (PendingDevice, error) {
	key := deviceLimiterPrefix + formatID(userID)
	if !s.limiter.allow(key) {
		return PendingDevice{}, ErrThrottled
	}
	code := NormalizeUserCode(userCode)
	var (
		name, remote string
		started      time.Time
	)
	now := s.clock.Now()
	err := s.pool.QueryRow(ctx, `SELECT client_name, remote_addr, created_at FROM toolrack.device_codes
		WHERE user_code_hash = $1 AND status = 'pending' AND expires_at > $2`, digest(code), now).Scan(&name, &remote, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		s.limiter.fail(key)
		return PendingDevice{}, ErrUnknownUserCode
	}
	if err != nil {
		return PendingDevice{}, err
	}
	return PendingDevice{UserCode: FormatUserCode(code), ClientName: name, Age: now.Sub(started), RemoteAddr: remote}, nil
}

// DecideDevice records a signed-in person's answer to a CLI sign-in.
func (s *Service) DecideDevice(ctx context.Context, userID int64, userCode string, approve bool) error {
	status := "denied"
	if approve {
		status = "approved"
	}
	tag, err := s.pool.Exec(ctx, `UPDATE toolrack.device_codes SET status = $3, user_id = $2
		WHERE user_code_hash = $1 AND status = 'pending' AND expires_at > $4`,
		digest(NormalizeUserCode(userCode)), userID, status, s.clock.Now())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUnknownUserCode
	}
	s.log.Info("CLI sign-in "+status, "user_id", userID)
	return nil
}

// PollDevice is the CLI asking whether its sign-in was approved. Approved,
// it signs the CLI in and returns the secret, once: the device code is used
// up. Any other state is a DeviceError.
func (s *Service) PollDevice(ctx context.Context, deviceCode string) (string, CLISession, error) {
	now := s.clock.Now()
	hash := digest(deviceCode)
	var (
		plain  string
		signIn CLISession
		// answer is the DeviceError to return. It is kept apart from the
		// transaction's own error, because the row changes made on the way
		// to an answer (the poll time, removing a used code) must commit.
		answer error
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			status     string
			userID     *int64
			clientName string
			expires    time.Time
			polled     *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT status, user_id, client_name, expires_at, last_polled_at
			FROM toolrack.device_codes WHERE device_hash = $1 FOR UPDATE`, hash).
			Scan(&status, &userID, &clientName, &expires, &polled)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !expires.After(now)) {
			answer = ErrExpiredToken
			return nil
		}
		if err != nil {
			return err
		}
		if status == "pending" {
			answer = ErrAuthorizationPending
			if polled != nil && now.Sub(*polled) < s.deviceInterval {
				answer = ErrSlowDown
			}
			_, err := tx.Exec(ctx, `UPDATE toolrack.device_codes SET last_polled_at = $2 WHERE device_hash = $1`, hash, now)
			return err
		}

		// Decided: the code is used up whatever the answer.
		if _, err := tx.Exec(ctx, `DELETE FROM toolrack.device_codes WHERE device_hash = $1`, hash); err != nil {
			return err
		}
		if status == "denied" || userID == nil {
			answer = ErrAccessDenied
			return nil
		}
		// The approver may have been disabled since.
		var enabled bool
		if err := tx.QueryRow(ctx, `SELECT disabled_at IS NULL FROM toolrack.users WHERE id = $1`, *userID).Scan(&enabled); err != nil {
			return err
		}
		if !enabled {
			answer = ErrAccessDenied
			return nil
		}
		// The sign-in is listed by its machine. A CLI that named none is
		// still told from the others by when it signed in.
		name := clientName
		if name == "" {
			name = "unnamed machine"
		}
		plain, signIn, err = s.openCLISession(ctx, tx, *userID, name)
		if errors.Is(err, ErrTooManyCLISessions) {
			answer = ErrAccessDenied
			return nil
		}
		return err
	})
	if err != nil {
		return "", CLISession{}, err
	}
	if answer != nil {
		return "", CLISession{}, answer
	}
	return plain, signIn, nil
}
