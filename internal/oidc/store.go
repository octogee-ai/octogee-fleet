package oidc

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	defaultKeyringService   = "octogee-fleet"
	macosSecurityBinary     = "/usr/bin/security"
	macosItemNotFoundExit   = 44
	macosMaxInteractiveLine = 3800
	envelopeVersion         = 1
	envelopeKeyBytes        = 32
	envelopeKeyPrefix       = "v1:"
)

// ErrKeyringUnavailable reports that the operating system keyring cannot be reached.
var ErrKeyringUnavailable = errors.New("OS keyring is unavailable")

// Keyring stores small secrets in the operating system's credential store.
type Keyring interface {
	Load(service, account string) ([]byte, bool, error)
	Save(service, account string, secret []byte) error
	Delete(service, account string) error
}

// Store keeps one session per environment, readable only by the operator.
type Store struct {
	Dir        string
	Keyring    Keyring
	Service    string
	WarnWriter io.Writer
}

// NewStore returns a store rooted at dir, using the platform keyring unless
// OCTOGEE_FLEET_TOKEN_STORE is set to "file".
func NewStore(dir string, getenv func(string) string) Store {
	return Store{
		Dir:     dir,
		Keyring: newKeyring(runtime.GOOS, exec.LookPath, getenv, runCommand),
	}
}

// StateDir returns where sessions live.
func StateDir(getenv func(string) string) (string, error) {
	if dir := getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "octogee-fleet"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the session directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "octogee-fleet"), nil
}

func (s Store) path(environment string) string {
	return filepath.Join(s.Dir, environment+".json")
}

func (s Store) serviceName() string {
	if s.Service != "" {
		return s.Service
	}
	return defaultKeyringService
}

func (s Store) aad(environment string) []byte {
	return []byte(s.serviceName() + "\x00" + environment)
}

type encryptedEnvelope struct {
	Version    int    `json:"v"`
	Encrypted  bool   `json:"encrypted"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// Load returns the environment's session, if there is one.
func (s Store) Load(environment string) (Session, bool, error) {
	if err := validateEnvironment(environment); err != nil {
		return Session{}, false, err
	}
	data, found, err := s.readFile(environment)
	if err != nil || !found {
		return Session{}, found, err
	}
	var probe struct {
		Encrypted bool `json:"encrypted"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return Session{}, false, fmt.Errorf("the session for %q is unreadable: %w", environment, err)
	}
	if !probe.Encrypted {
		session, err := decodeSession(environment, data)
		if err != nil {
			return Session{}, false, err
		}
		return session, true, nil
	}
	if s.Keyring == nil {
		return Session{}, false, fmt.Errorf("the session for %q requires the OS keyring: %w", environment, ErrKeyringUnavailable)
	}
	storedKey, keyFound, err := s.Keyring.Load(s.serviceName(), environment)
	if err != nil {
		return Session{}, false, fmt.Errorf("read the session key: %w", err)
	}
	if !keyFound {
		return Session{}, false, fmt.Errorf("the session key for %q is missing from the OS keyring", environment)
	}
	key, err := decodeEnvelopeKey(storedKey)
	if err != nil {
		return Session{}, false, fmt.Errorf("decode the session key for %q: %w", environment, err)
	}
	plaintext, err := decryptEnvelope(data, key, s.aad(environment))
	if err != nil {
		return Session{}, false, fmt.Errorf("decrypt the session for %q: %w", environment, err)
	}
	session, err := decodeSession(environment, plaintext)
	if err != nil {
		return Session{}, false, err
	}
	return session, true, nil
}

// Save replaces the environment's session.
func (s Store) Save(environment string, session Session) error {
	if err := validateEnvironment(environment); err != nil {
		return err
	}
	plaintext, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("encode the session: %w", err)
	}
	fallback := false
	if s.Keyring != nil {
		key := make([]byte, envelopeKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return fmt.Errorf("generate a session key: %w", err)
		}
		envelopeBytes, err := encryptEnvelope(plaintext, key, s.aad(environment))
		if err != nil {
			return fmt.Errorf("encrypt the session: %w", err)
		}
		err = s.Keyring.Save(s.serviceName(), environment, encodeEnvelopeKey(key))
		if err == nil {
			return s.saveFile(environment, envelopeBytes)
		}
		if !errors.Is(err, ErrKeyringUnavailable) {
			return fmt.Errorf("write the session key: %w", err)
		}
		if delErr := s.Keyring.Delete(s.serviceName(), environment); delErr != nil && !errors.Is(delErr, ErrKeyringUnavailable) {
			return fmt.Errorf("clear the stale session key: %w", delErr)
		}
		fallback = true
	}
	if err := s.saveFile(environment, plaintext); err != nil {
		return err
	}
	if fallback {
		w := s.WarnWriter
		if w == nil {
			w = os.Stderr
		}
		fmt.Fprintf(w, "warning: OS keyring unavailable; stored session for %q unencrypted in owner-only (0600) file %s\n", environment, s.path(environment))
	}
	return nil
}

// Delete forgets the environment's session.
func (s Store) Delete(environment string) error {
	if err := validateEnvironment(environment); err != nil {
		return err
	}
	var keyringErr error
	if s.Keyring != nil {
		if err := s.Keyring.Delete(s.serviceName(), environment); err != nil && !errors.Is(err, ErrKeyringUnavailable) {
			keyringErr = fmt.Errorf("delete the session key: %w", err)
		}
	}
	fileErr := s.deleteFile(environment)
	if keyringErr != nil {
		return keyringErr
	}
	return fileErr
}

func encodeEnvelopeKey(key []byte) []byte {
	return []byte(envelopeKeyPrefix + hex.EncodeToString(key))
}

func decodeEnvelopeKey(raw []byte) ([]byte, error) {
	text := strings.TrimSpace(string(raw))
	hexKey, ok := strings.CutPrefix(text, envelopeKeyPrefix)
	if !ok {
		return nil, errors.New("unsupported key format")
	}
	key, err := hex.DecodeString(hexKey)
	if err != nil || len(key) != envelopeKeyBytes {
		return nil, errors.New("invalid key length")
	}
	return key, nil
}

func encryptEnvelope(plaintext, key, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ciphertext := aead.Seal(nil, nonce, plaintext, aad)
	return json.Marshal(encryptedEnvelope{
		Version:    envelopeVersion,
		Encrypted:  true,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	})
}

func decryptEnvelope(data, key, aad []byte) ([]byte, error) {
	var env encryptedEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if env.Version != envelopeVersion || !env.Encrypted {
		return nil, errors.New("unsupported session envelope")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, errors.New("invalid session nonce")
	}
	return aead.Open(nil, nonce, ciphertext, aad)
}

func (s Store) readFile(environment string) ([]byte, bool, error) {
	if s.Dir == "" {
		return nil, false, nil
	}
	dirInfo, err := os.Lstat(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the session directory: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return nil, false, fmt.Errorf("session directory %q is not a regular directory", s.Dir)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return nil, false, fmt.Errorf("session directory %q has unsafe permissions %o", s.Dir, dirInfo.Mode().Perm())
	}

	target := s.path(environment)
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the session: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("session file %q is not a regular file", target)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, false, fmt.Errorf("session file %q has unsafe permissions %o", target, info.Mode().Perm())
	}

	file, err := os.Open(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read the session: %w", err)
	}
	defer file.Close()

	fdInfo, err := file.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("read the session: %w", err)
	}
	if !os.SameFile(info, fdInfo) || !fdInfo.Mode().IsRegular() || fdInfo.Mode().Perm()&0o077 != 0 {
		return nil, false, fmt.Errorf("session file %q failed permission verification", target)
	}

	data, err := io.ReadAll(file)
	if err != nil {
		return nil, false, fmt.Errorf("read the session: %w", err)
	}
	return data, true, nil
}

func (s Store) saveFile(environment string, data []byte) error {
	if s.Dir == "" {
		return errors.New("write the session: session directory is empty")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("create the session directory: %w", err)
	}
	dirInfo, err := os.Lstat(s.Dir)
	if err != nil {
		return fmt.Errorf("inspect the session directory: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("session directory %q is not a regular directory", s.Dir)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		if err := os.Chmod(s.Dir, 0o700); err != nil {
			return fmt.Errorf("tighten session directory permissions: %w", err)
		}
		dirInfo, err = os.Lstat(s.Dir)
		if err != nil {
			return fmt.Errorf("verify session directory permissions: %w", err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			return fmt.Errorf("session directory %q has unsafe permissions %o", s.Dir, dirInfo.Mode().Perm())
		}
	}

	target := s.path(environment)
	if existing, err := os.Lstat(target); err == nil {
		if existing.Mode()&os.ModeSymlink != 0 || !existing.Mode().IsRegular() {
			return fmt.Errorf("session file %q is not a regular file", target)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect the session file: %w", err)
	}

	temporary, err := os.CreateTemp(s.Dir, environment+".*.tmp")
	if err != nil {
		return fmt.Errorf("write the session: %w", err)
	}
	defer os.Remove(temporary.Name())

	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("write the session: %w", err)
	}
	tmpInfo, err := temporary.Stat()
	if err != nil {
		temporary.Close()
		return fmt.Errorf("write the session: %w", err)
	}
	if tmpInfo.Mode().Perm() != 0o600 {
		temporary.Close()
		return fmt.Errorf("temporary session file has unsafe permissions %o", tmpInfo.Mode().Perm())
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write the session: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("write the session: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("write the session: %w", err)
	}
	if err := os.Rename(temporary.Name(), target); err != nil {
		return fmt.Errorf("write the session: %w", err)
	}
	finalInfo, err := os.Lstat(target)
	if err != nil {
		return fmt.Errorf("verify the session file: %w", err)
	}
	if finalInfo.Mode()&os.ModeSymlink != 0 || !finalInfo.Mode().IsRegular() || finalInfo.Mode().Perm() != 0o600 {
		return fmt.Errorf("session file %q failed permission verification", target)
	}
	return nil
}

func (s Store) deleteFile(environment string) error {
	if s.Dir == "" {
		return nil
	}
	err := os.Remove(s.path(environment))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete the session: %w", err)
	}
	return nil
}

func decodeSession(environment string, data []byte) (Session, error) {
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return Session{}, fmt.Errorf("the session for %q is unreadable: %w", environment, err)
	}
	return session, nil
}

func validateEnvironment(environment string) error {
	if environment == "" || environment == "." || environment == ".." {
		return fmt.Errorf("invalid environment name %q", environment)
	}
	for _, r := range environment {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid environment name %q", environment)
		}
	}
	return nil
}

type commandRunner func(name string, args []string, stdin []byte) (stdout, stderr []byte, exitCode int, err error)

func runCommand(name string, args []string, stdin []byte) ([]byte, []byte, int, error) {
	cmd := exec.Command(name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return stdout.Bytes(), stderr.Bytes(), exitCode, err
}

func newKeyring(
	goos string,
	lookPath func(string) (string, error),
	getenv func(string) string,
	run commandRunner,
) Keyring {
	if getenv != nil && strings.EqualFold(getenv("OCTOGEE_FLEET_TOKEN_STORE"), "file") {
		return nil
	}
	return platformKeyring(goos, lookPath, getenv, run)
}

func platformKeyring(
	goos string,
	lookPath func(string) (string, error),
	getenv func(string) string,
	run commandRunner,
) Keyring {
	switch goos {
	case "darwin":
		path, err := lookPath(macosSecurityBinary)
		if err != nil {
			return nil
		}
		return macosKeyring{binary: path, run: run}
	case "linux":
		if getenv == nil || getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			return nil
		}
		path, err := lookPath("secret-tool")
		if err != nil {
			return nil
		}
		return secretToolKeyring{binary: path, run: run}
	default:
		return nil
	}
}

type macosKeyring struct {
	binary string
	run    commandRunner
}

func (k macosKeyring) Load(service, account string) ([]byte, bool, error) {
	stdout, stderr, exitCode, err := k.run(k.binary, []string{"find-generic-password", "-s", service, "-a", account, "-w"}, nil)
	if err != nil || exitCode != 0 {
		if exitCode == macosItemNotFoundExit || strings.Contains(string(stderr), "could not be found in the keychain") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	trimmed := bytes.TrimRight(stdout, "\r\n")
	if len(trimmed) > 0 && !bytes.HasPrefix(trimmed, []byte(envelopeKeyPrefix)) && trimmed[0] != '{' {
		if decoded, decodeErr := hex.DecodeString(string(trimmed)); decodeErr == nil {
			return decoded, true, nil
		}
	}
	return trimmed, true, nil
}

func (k macosKeyring) Save(service, account string, secret []byte) error {
	script := fmt.Sprintf(
		"add-generic-password -U -s %s -a %s -X %s\n",
		strconv.Quote(service),
		strconv.Quote(account),
		hex.EncodeToString(secret),
	)
	if len(script) > macosMaxInteractiveLine {
		return fmt.Errorf("%w: secret exceeds macOS security interactive line limit", ErrKeyringUnavailable)
	}
	_, stderr, exitCode, err := k.run(k.binary, []string{"-i"}, []byte(script))
	if err != nil || exitCode != 0 {
		return fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	return nil
}

func (k macosKeyring) Delete(service, account string) error {
	_, stderr, exitCode, err := k.run(k.binary, []string{"delete-generic-password", "-s", service, "-a", account}, nil)
	if err != nil || exitCode != 0 {
		if exitCode == macosItemNotFoundExit || strings.Contains(string(stderr), "could not be found in the keychain") {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	return nil
}

type secretToolKeyring struct {
	binary string
	run    commandRunner
}

func (k secretToolKeyring) Load(service, account string) ([]byte, bool, error) {
	stdout, stderr, exitCode, err := k.run(k.binary, []string{"lookup", "service", service, "account", account}, nil)
	if err != nil || exitCode != 0 {
		if exitCode == 1 && len(bytes.TrimSpace(stderr)) == 0 && len(bytes.TrimSpace(stdout)) == 0 {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	return bytes.TrimRight(stdout, "\r\n"), true, nil
}

func (k secretToolKeyring) Save(service, account string, secret []byte) error {
	_, stderr, exitCode, err := k.run(
		k.binary,
		[]string{"store", "--label=" + service, "service", service, "account", account},
		secret,
	)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	return nil
}

func (k secretToolKeyring) Delete(service, account string) error {
	_, stderr, exitCode, err := k.run(k.binary, []string{"clear", "service", service, "account", account}, nil)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("%w: %s", ErrKeyringUnavailable, strings.TrimSpace(string(stderr)))
	}
	return nil
}
