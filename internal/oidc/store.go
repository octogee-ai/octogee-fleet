package oidc

import (
	"bytes"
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
	defaultKeyringService = "octogee-fleet"
	macosSecurityBinary   = "/usr/bin/security"
	macosItemNotFoundExit = 44
)

var ErrKeyringUnavailable = errors.New("OS keyring is unavailable")

type Keyring interface {
	Load(service, account string) ([]byte, bool, error)
	Save(service, account string, secret []byte) error
	Delete(service, account string) error
}

type Store struct {
	Dir     string
	Keyring Keyring
	Service string
}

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

func (s Store) resolveKeyring() Keyring {
	if s.Keyring != nil {
		return s.Keyring
	}
	if strings.EqualFold(os.Getenv("OCTOGEE_FLEET_TOKEN_STORE"), "file") {
		return nil
	}
	if isTempPath(s.Dir) {
		return nil
	}
	return platformKeyring(runtime.GOOS, exec.LookPath, os.Getenv, runCommand)
}

func (s Store) Load(environment string) (Session, bool, error) {
	if err := validateEnvironment(environment); err != nil {
		return Session{}, false, err
	}
	if kr := s.resolveKeyring(); kr != nil {
		data, found, err := kr.Load(s.serviceName(), environment)
		if err == nil && found {
			session, decodeErr := decodeSession(environment, data)
			if decodeErr != nil {
				return Session{}, false, decodeErr
			}
			return session, true, nil
		}
		if err != nil && !errors.Is(err, ErrKeyringUnavailable) {
			return Session{}, false, fmt.Errorf("read the session: %w", err)
		}
	}
	return s.loadFile(environment)
}

func (s Store) Save(environment string, session Session) error {
	if err := validateEnvironment(environment); err != nil {
		return err
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("encode the session: %w", err)
	}
	if kr := s.resolveKeyring(); kr != nil {
		err := kr.Save(s.serviceName(), environment, data)
		if err == nil {
			_ = s.deleteFile(environment)
			return nil
		}
		if !errors.Is(err, ErrKeyringUnavailable) {
			return fmt.Errorf("write the session: %w", err)
		}
	}
	return s.saveFile(environment, data)
}

func (s Store) Delete(environment string) error {
	if err := validateEnvironment(environment); err != nil {
		return err
	}
	if kr := s.resolveKeyring(); kr != nil {
		err := kr.Delete(s.serviceName(), environment)
		if err != nil && !errors.Is(err, ErrKeyringUnavailable) {
			return fmt.Errorf("delete the session: %w", err)
		}
	}
	return s.deleteFile(environment)
}

func (s Store) loadFile(environment string) (Session, bool, error) {
	if s.Dir == "" {
		return Session{}, false, nil
	}
	dirInfo, err := os.Lstat(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("read the session directory: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return Session{}, false, fmt.Errorf("session directory %q is not a regular directory", s.Dir)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return Session{}, false, fmt.Errorf("session directory %q has unsafe permissions %o", s.Dir, dirInfo.Mode().Perm())
	}

	target := s.path(environment)
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("read the session: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return Session{}, false, fmt.Errorf("session file %q is not a regular file", target)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return Session{}, false, fmt.Errorf("session file %q has unsafe permissions %o", target, info.Mode().Perm())
	}

	file, err := os.Open(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Session{}, false, nil
		}
		return Session{}, false, fmt.Errorf("read the session: %w", err)
	}
	defer file.Close()

	fdInfo, err := file.Stat()
	if err != nil {
		return Session{}, false, fmt.Errorf("read the session: %w", err)
	}
	if !os.SameFile(info, fdInfo) || !fdInfo.Mode().IsRegular() || fdInfo.Mode().Perm()&0o077 != 0 {
		return Session{}, false, fmt.Errorf("session file %q failed permission verification", target)
	}

	data, err := io.ReadAll(file)
	if err != nil {
		return Session{}, false, fmt.Errorf("read the session: %w", err)
	}
	session, err := decodeSession(environment, data)
	if err != nil {
		return Session{}, false, err
	}
	return session, true, nil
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

func isTempPath(dir string) bool {
	if dir == "" {
		return false
	}
	cleanDir := filepath.Clean(dir)
	for _, root := range []string{os.TempDir(), "/tmp"} {
		if root == "" {
			continue
		}
		if isWithinDir(cleanDir, root) {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
			if isWithinDir(cleanDir, resolved) {
				return true
			}
		}
	}
	return false
}

func isWithinDir(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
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
		if getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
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
	if len(trimmed) > 0 && trimmed[0] != '{' {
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
