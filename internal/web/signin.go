package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SecretFile is the sign-in key's file name in the private state directory.
const SecretFile = "web-sign-in.key"

const (
	// SessionLife is how long a sign-in lasts on one device.
	SessionLife = 30 * 24 * time.Hour
	// MaxLinkLife caps how long a sign-in link can stay usable.
	MaxLinkLife = time.Hour
	// DefaultLinkLife is how long `mantik web link` links last by default.
	DefaultLinkLife = 10 * time.Minute

	linkKind    = "sign-in-link"
	sessionKind = "session"
	secretBytes = 32
)

// LoadSecret reads the sign-in key from dir, creating the directory and a new
// random key with mode 0600 when there is none. It refuses a key file that
// other users can read or write.
func LoadSecret(dir string) ([]byte, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the state directory: %w", err)
	}
	path := filepath.Join(dir, SecretFile)
	key := make([]byte, secretBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.WriteString(hex.EncodeToString(key) + "\n")
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
			return nil, fmt.Errorf("write %s: %w", path, err)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must be a regular file with mode 0600", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err = hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != secretBytes {
		return nil, fmt.Errorf("%s does not hold a sign-in key; delete it to make a new one", path)
	}
	return key, nil
}

// SignInLink returns a one-time link to base's sign-in page that stays usable
// for life (at most MaxLinkLife).
func SignInLink(base *url.URL, secret []byte, now time.Time, life time.Duration) (string, error) {
	if len(secret) != secretBytes {
		return "", errors.New("invalid sign-in key")
	}
	if life <= 0 || life > MaxLinkLife {
		return "", fmt.Errorf("a sign-in link lasts more than 0 and at most %s", MaxLinkLife)
	}
	if base == nil || base.Scheme != "http" && base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", errors.New("the web app URL must be an HTTP or HTTPS origin")
	}
	code, err := sign(secret, linkKind, now.Add(life))
	if err != nil {
		return "", err
	}
	u := *base
	u.Path = strings.TrimSuffix(u.Path, "/") + "/sign-in"
	u.RawPath = ""
	u.RawQuery = url.Values{"code": {code}}.Encode()
	return u.String(), nil
}

// sign makes "<expiry>.<id>.<mac>", where the MAC covers the kind, so a link
// code cannot be used as a session cookie or the other way round.
func sign(secret []byte, kind string, expires time.Time) (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	payload := strconv.FormatInt(expires.Unix(), 10) + "." + hex.EncodeToString(id)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(secret, kind, payload)), nil
}

// verify checks a value made by sign and returns its expiry and id.
func verify(secret []byte, kind, value string, now time.Time) (expires time.Time, id string, ok bool) {
	if len(value) > 256 {
		return time.Time{}, "", false
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return time.Time{}, "", false
	}
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, mac(secret, kind, parts[0]+"."+parts[1])) {
		return time.Time{}, "", false
	}
	unix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", false
	}
	expires = time.Unix(unix, 0)
	if !now.Before(expires) {
		return time.Time{}, "", false
	}
	return expires, parts[1], true
}

func mac(secret []byte, kind, payload string) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(kind + "\x00" + payload))
	return h.Sum(nil)
}
