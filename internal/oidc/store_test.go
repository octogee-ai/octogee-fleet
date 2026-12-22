package oidc

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) Store {
	t.Helper()
	return Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet")}
}

func TestStoreRoundTripsOneSessionPerEnvironment(t *testing.T) {
	store := newStore(t)
	if err := store.Save("test", Session{IDToken: "t", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("prod", Session{IDToken: "p"}); err != nil {
		t.Fatal(err)
	}
	session, found, err := store.Load("test")
	if err != nil || !found || session.IDToken != "t" || session.RefreshToken != "r" {
		t.Fatalf("session %+v, found %v, error %v", session, found, err)
	}
}

func TestStoreKeepsSessionsPrivateToTheOperator(t *testing.T) {
	store := newStore(t)
	if err := store.Save("test", Session{IDToken: "t"}); err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(filepath.Join(store.Dir, "test.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := file.Mode().Perm(); got != 0o600 {
		t.Fatalf("session file mode %o", got)
	}
	directory, err := os.Stat(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := directory.Mode().Perm(); got != 0o700 {
		t.Fatalf("session directory mode %o", got)
	}
}

func TestStoreReplacingASessionLeavesNoTemporaryFiles(t *testing.T) {
	store := newStore(t)
	for _, token := range []string{"first", "second"} {
		if err := store.Save("test", Session{IDToken: token}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one session file, saw %v", entries)
	}
	session, _, err := store.Load("test")
	if err != nil || session.IDToken != "second" {
		t.Fatalf("session %+v, error %v", session, err)
	}
}

func TestStoreReportsAMissingSession(t *testing.T) {
	_, found, err := newStore(t).Load("test")
	if err != nil || found {
		t.Fatalf("found %v, error %v", found, err)
	}
}

func TestStoreRefusesAnUnreadableSession(t *testing.T) {
	store := newStore(t)
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, "test.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load("test"); err == nil {
		t.Fatal("expected a refusal")
	}
}

func TestStoreDeleteForgetsTheSession(t *testing.T) {
	store := newStore(t)
	if err := store.Save("test", Session{IDToken: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("test"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Load("test"); err != nil || found {
		t.Fatalf("found %v, error %v", found, err)
	}
}

func TestStoreDeleteOfAMissingSessionSucceeds(t *testing.T) {
	if err := newStore(t).Delete("test"); err != nil {
		t.Fatal(err)
	}
}

func TestStateDirPrefersTheXDGDirectory(t *testing.T) {
	dir, err := StateDir(func(name string) string {
		if name == "XDG_STATE_HOME" {
			return "/state"
		}
		return ""
	})
	if err != nil || dir != filepath.Join("/state", "octogee-fleet") {
		t.Fatalf("dir %q, error %v", dir, err)
	}
}

func TestStateDirFallsBackToTheHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "/home/operator")
	dir, err := StateDir(func(string) string { return "" })
	if err != nil || dir != filepath.Join("/home/operator", ".local", "state", "octogee-fleet") {
		t.Fatalf("dir %q, error %v", dir, err)
	}
}

type memoryKeyring struct {
	items       map[string][]byte
	unavailable bool
}

func (m *memoryKeyring) Load(service, account string) ([]byte, bool, error) {
	if m.unavailable {
		return nil, false, ErrKeyringUnavailable
	}
	data, ok := m.items[service+":"+account]
	return data, ok, nil
}

func (m *memoryKeyring) Save(service, account string, secret []byte) error {
	if m.unavailable {
		return ErrKeyringUnavailable
	}
	if m.items == nil {
		m.items = map[string][]byte{}
	}
	m.items[service+":"+account] = append([]byte(nil), secret...)
	return nil
}

func (m *memoryKeyring) Delete(service, account string) error {
	if m.unavailable {
		return ErrKeyringUnavailable
	}
	delete(m.items, service+":"+account)
	return nil
}

func TestStoreEncryptsSessionOnDiskWithKeyringKeyAndHidesPlaintext(t *testing.T) {
	kr := &memoryKeyring{}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(store.Dir, "prod.json")
	if err := os.WriteFile(legacyPath, []byte(`{"idToken":"old-plain"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.Save("prod", Session{IDToken: "fresh-id-secret", RefreshToken: "fresh-refresh-secret"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "fresh-id-secret") || strings.Contains(string(raw), "fresh-refresh-secret") || strings.Contains(string(raw), "old-plain") {
		t.Fatalf("plaintext token leaked to disk: %s", raw)
	}
	session, found, err := store.Load("prod")
	if err != nil || !found || session.IDToken != "fresh-id-secret" || session.RefreshToken != "fresh-refresh-secret" {
		t.Fatalf("session %+v, found %v, err %v", session, found, err)
	}
	if err := store.Delete("prod"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected file to be deleted, got %v", err)
	}
	if _, found, err := store.Load("prod"); err != nil || found {
		t.Fatalf("expected deleted session, found %v, err %v", found, err)
	}
}

func TestStoreHandlesLargeSessionOver4KBWithMacOSInteractiveLineLimit(t *testing.T) {
	const lineLimit = 4096
	stored := map[string]string{}
	var calls [][]string
	var maxStdinLine int

	kr := macosKeyring{
		binary: "/usr/bin/security",
		run: func(name string, args []string, stdin []byte) ([]byte, []byte, int, error) {
			calls = append(calls, append([]string{name}, args...))
			switch {
			case len(args) == 1 && args[0] == "-i":
				for _, line := range strings.Split(strings.TrimRight(string(stdin), "\n"), "\n") {
					if len(line) > maxStdinLine {
						maxStdinLine = len(line)
					}
					if len(line) >= lineLimit {
						return nil, []byte(`unknown command "aaa"`), 1, errors.New("exit 1")
					}
				}
				line := strings.TrimSpace(string(stdin))
				idx := strings.LastIndex(line, "-X ")
				if idx < 0 {
					return nil, []byte("missing -X"), 1, errors.New("exit 1")
				}
				rawHex := strings.TrimSpace(line[idx+3:])
				decoded, err := hex.DecodeString(rawHex)
				if err != nil {
					return nil, []byte("bad hex"), 1, errors.New("exit 1")
				}
				stored["prod"] = string(decoded)
				return nil, nil, 0, nil
			case len(args) > 0 && args[0] == "find-generic-password":
				val, ok := stored["prod"]
				if !ok {
					return nil, []byte("could not be found in the keychain"), 44, errors.New("exit 44")
				}
				return []byte(val + "\n"), nil, 0, nil
			case len(args) > 0 && args[0] == "delete-generic-password":
				delete(stored, "prod")
				return nil, nil, 0, nil
			default:
				return nil, []byte("unexpected"), 1, errors.New("exit 1")
			}
		},
	}

	largeIDToken := "hdr." + strings.Repeat("A", 6000) + ".sig"
	largeRefresh := "ref-" + strings.Repeat("B", 2000)
	want := Session{
		IDToken:      largeIDToken,
		RefreshToken: largeRefresh,
		Binding:      Binding{Issuer: "https://okta.example", ClientID: "fleet", APIOrigin: "https://admin.example"},
	}

	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
	if err := store.Save("prod", want); err != nil {
		t.Fatalf("save large session failed: %v", err)
	}
	if maxStdinLine == 0 || maxStdinLine >= 512 {
		t.Fatalf("expected small key-only security -i stdin line, got %d bytes", maxStdinLine)
	}
	for _, arg := range calls[0] {
		if strings.Contains(arg, "AAAA") || strings.Contains(arg, "BBBB") {
			t.Fatalf("secret leaked into argv: %v", calls[0])
		}
	}
	diskData, err := os.ReadFile(filepath.Join(store.Dir, "prod.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskData), largeIDToken) || strings.Contains(string(diskData), largeRefresh) {
		t.Fatal("plaintext large session leaked to disk")
	}

	got, found, err := store.Load("prod")
	if err != nil || !found || got != want {
		t.Fatalf("loaded session mismatch: found=%v err=%v", found, err)
	}
}

func TestStoreRejectsCrossEnvironmentEncryptedFileTransplant(t *testing.T) {
	kr := &memoryKeyring{}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
	if err := store.Save("test", Session{IDToken: "test-token"}); err != nil {
		t.Fatal(err)
	}
	kr.items["octogee-fleet:prod"] = append([]byte(nil), kr.items["octogee-fleet:test"]...)
	data, err := os.ReadFile(filepath.Join(store.Dir, "test.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, "prod.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load("prod"); err == nil {
		t.Fatal("expected AAD mismatch when transplanting encrypted file across environments")
	}
}

func TestStoreStaleKeychainEntryCannotHideNewerFallbackSession(t *testing.T) {
	kr := &memoryKeyring{}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}

	if err := store.Save("prod", Session{IDToken: "v1-id", RefreshToken: "v1-refresh"}); err != nil {
		t.Fatal(err)
	}
	kr.unavailable = true
	if err := store.Save("prod", Session{IDToken: "v2-id", RefreshToken: "v2-refresh"}); err != nil {
		t.Fatal(err)
	}
	kr.unavailable = false

	got, found, err := store.Load("prod")
	if err != nil || !found || got.IDToken != "v2-id" || got.RefreshToken != "v2-refresh" {
		t.Fatalf("expected newer fallback session v2, got %+v found=%v err=%v", got, found, err)
	}
}

func TestStoreEncryptedFileFailsClosedWhenKeyringUnavailable(t *testing.T) {
	kr := &memoryKeyring{}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
	if err := store.Save("prod", Session{IDToken: "v1-id"}); err != nil {
		t.Fatal(err)
	}
	kr.unavailable = true
	if _, _, err := store.Load("prod"); !errors.Is(err, ErrKeyringUnavailable) {
		t.Fatalf("expected ErrKeyringUnavailable when loading encrypted file without keyring, got %v", err)
	}
}

func TestStoreFallsBackToPrivateFileWhenKeyringUnavailable(t *testing.T) {
	kr := &memoryKeyring{unavailable: true}
	var warnings bytes.Buffer
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr, WarnWriter: &warnings}
	if err := store.Save("ci", Session{IDToken: "ci-id", RefreshToken: "ci-refresh"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(store.Dir, "ci.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 fallback file, got %o", info.Mode().Perm())
	}
	session, found, err := store.Load("ci")
	if err != nil || !found || session.IDToken != "ci-id" || session.RefreshToken != "ci-refresh" {
		t.Fatalf("session %+v, found %v, err %v", session, found, err)
	}
	warn := warnings.String()
	if !strings.Contains(warn, "keyring") || !strings.Contains(warn, "unencrypted") || !strings.Contains(warn, "0600") {
		t.Fatalf("expected unencrypted fallback warning, got %q", warn)
	}
	if strings.Contains(warn, "ci-id") || strings.Contains(warn, "ci-refresh") {
		t.Fatalf("warning leaked secret token material: %q", warn)
	}
}

func TestStoreDoesNotWarnWhenKeyringSucceedsOrIsDisabled(t *testing.T) {
	var warnings bytes.Buffer
	withKeyring := Store{Dir: filepath.Join(t.TempDir(), "kr"), Keyring: &memoryKeyring{}, WarnWriter: &warnings}
	if err := withKeyring.Save("prod", Session{IDToken: "id-secret"}); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() != 0 {
		t.Fatalf("unexpected warning when keyring succeeded: %q", warnings.String())
	}

	fileOnly := Store{Dir: filepath.Join(t.TempDir(), "file"), Keyring: nil, WarnWriter: &warnings}
	if err := fileOnly.Save("prod", Session{IDToken: "id-secret"}); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() != 0 {
		t.Fatalf("unexpected warning when keyring is nil: %q", warnings.String())
	}
}

func TestStoreRefusesLoosePermissionsAndSymlinksOnRead(t *testing.T) {
	t.Run("world-readable file", func(t *testing.T) {
		store := newStore(t)
		if err := os.MkdirAll(store.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(store.Dir, "test.json")
		if err := os.WriteFile(path, []byte(`{"idToken":"t"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Load("test"); err == nil {
			t.Fatal("expected refusal for 0644 session file")
		}
	})

	t.Run("group-accessible directory", func(t *testing.T) {
		store := newStore(t)
		if err := os.MkdirAll(store.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(store.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(store.Dir, "test.json")
		if err := os.WriteFile(path, []byte(`{"idToken":"t"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Load("test"); err == nil {
			t.Fatal("expected refusal for 0755 session directory")
		}
	})

	t.Run("symlinked file", func(t *testing.T) {
		store := newStore(t)
		if err := os.MkdirAll(store.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "real.json")
		if err := os.WriteFile(target, []byte(`{"idToken":"t"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(store.Dir, "test.json")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Load("test"); err == nil {
			t.Fatal("expected refusal for symlinked session file")
		}
	})
}

func TestStoreTightensExistingDirectoryPermissionsOnSaveAndRejectsSymlinkTarget(t *testing.T) {
	store := newStore(t)
	if err := os.MkdirAll(store.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("test", Session{IDToken: "t"}); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected Save to tighten directory to 0700, got %o", dirInfo.Mode().Perm())
	}

	target := filepath.Join(t.TempDir(), "victim")
	if err := os.Symlink(target, filepath.Join(store.Dir, "evil.json")); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("evil", Session{IDToken: "t"}); err == nil {
		t.Fatal("expected Save to refuse symlink target")
	}
}

func TestStoreRejectsInvalidEnvironmentNames(t *testing.T) {
	store := newStore(t)
	for _, bad := range []string{"", ".", "..", "../escape", "a/b", "a\\b", "bad\x00name"} {
		if err := store.Save(bad, Session{IDToken: "t"}); err == nil {
			t.Fatalf("expected Save(%q) to fail", bad)
		}
		if _, _, err := store.Load(bad); err == nil {
			t.Fatalf("expected Load(%q) to fail", bad)
		}
		if err := store.Delete(bad); err == nil {
			t.Fatalf("expected Delete(%q) to fail", bad)
		}
	}
}

func TestMacOSKeyringUsesStdinWithoutSecretInArgvAndRejectsOversizedSecrets(t *testing.T) {
	var savedHex string
	var calls [][]string
	var stdins []string

	kr := macosKeyring{
		binary: "/usr/bin/security",
		run: func(name string, args []string, stdin []byte) ([]byte, []byte, int, error) {
			calls = append(calls, append([]string{name}, args...))
			stdins = append(stdins, string(stdin))
			switch {
			case len(args) == 1 && args[0] == "-i":
				line := strings.TrimSpace(string(stdin))
				idx := strings.LastIndex(line, "-X ")
				if idx < 0 {
					return nil, []byte("missing -X"), 1, errors.New("exit 1")
				}
				savedHex = strings.TrimSpace(line[idx+3:])
				return nil, nil, 0, nil
			case len(args) > 0 && args[0] == "find-generic-password":
				if savedHex == "" {
					return nil, []byte("could not be found in the keychain"), 44, errors.New("exit 44")
				}
				return []byte(savedHex + "\n"), nil, 0, nil
			case len(args) > 0 && args[0] == "delete-generic-password":
				savedHex = ""
				return nil, nil, 0, nil
			default:
				return nil, []byte("unexpected"), 1, errors.New("exit 1")
			}
		},
	}

	payload := []byte("v1:" + strings.Repeat("a", 64))
	if err := kr.Save("octogee-fleet", "prod", payload); err != nil {
		t.Fatal(err)
	}
	for _, arg := range calls[0] {
		if strings.Contains(arg, string(payload)) || strings.Contains(arg, hex.EncodeToString(payload)) {
			t.Fatalf("secret leaked into argv: %v", calls[0])
		}
	}
	if !strings.Contains(stdins[0], hex.EncodeToString(payload)) {
		t.Fatalf("expected hex secret in stdin, got %q", stdins[0])
	}
	got, found, err := kr.Load("octogee-fleet", "prod")
	if err != nil || !found || string(got) != string(payload) {
		t.Fatalf("got %q, found %v, err %v", got, found, err)
	}
	if err := kr.Delete("octogee-fleet", "prod"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := kr.Load("octogee-fleet", "prod"); err != nil || found {
		t.Fatalf("expected missing after delete, found %v, err %v", found, err)
	}

	callsBefore := len(calls)
	if err := kr.Save("octogee-fleet", "prod", []byte(strings.Repeat("x", 2048))); !errors.Is(err, ErrKeyringUnavailable) {
		t.Fatalf("expected ErrKeyringUnavailable for oversized macOS keychain line, got %v", err)
	}
	if len(calls) != callsBefore {
		t.Fatal("expected oversized secret to be refused before invoking security")
	}
}

func TestSecretToolKeyringPassesSecretViaStdinAndHandlesHeadlessUnavailable(t *testing.T) {
	stored := map[string][]byte{}
	var lastArgs []string

	kr := secretToolKeyring{
		binary: "/usr/bin/secret-tool",
		run: func(name string, args []string, stdin []byte) ([]byte, []byte, int, error) {
			lastArgs = append([]string{name}, args...)
			switch args[0] {
			case "store":
				stored[args[3]+":"+args[5]] = append([]byte(nil), stdin...)
				return nil, nil, 0, nil
			case "lookup":
				val, ok := stored[args[2]+":"+args[4]]
				if !ok {
					return nil, nil, 1, errors.New("exit 1")
				}
				return val, nil, 0, nil
			case "clear":
				delete(stored, args[2]+":"+args[4])
				return nil, nil, 0, nil
			default:
				return nil, []byte("bad"), 1, errors.New("exit 1")
			}
		},
	}

	payload := []byte("v1:" + strings.Repeat("b", 64))
	if err := kr.Save("octogee-fleet", "prod", payload); err != nil {
		t.Fatal(err)
	}
	for _, arg := range lastArgs {
		if strings.Contains(arg, string(payload)) {
			t.Fatalf("secret leaked into argv: %v", lastArgs)
		}
	}
	got, found, err := kr.Load("octogee-fleet", "prod")
	if err != nil || !found || string(got) != string(payload) {
		t.Fatalf("got %q, found %v, err %v", got, found, err)
	}
	if err := kr.Delete("octogee-fleet", "prod"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := kr.Load("octogee-fleet", "prod"); err != nil || found {
		t.Fatalf("expected not found, found %v, err %v", found, err)
	}

	headless := secretToolKeyring{
		binary: "/usr/bin/secret-tool",
		run: func(string, []string, []byte) ([]byte, []byte, int, error) {
			return nil, []byte("Cannot autolaunch D-Bus without X11 $DISPLAY"), 1, errors.New("exit 1")
		},
	}
	if _, _, err := headless.Load("octogee-fleet", "prod"); !errors.Is(err, ErrKeyringUnavailable) {
		t.Fatalf("expected ErrKeyringUnavailable on D-Bus failure, got %v", err)
	}
	if err := headless.Save("octogee-fleet", "prod", payload); !errors.Is(err, ErrKeyringUnavailable) {
		t.Fatalf("expected ErrKeyringUnavailable on save failure, got %v", err)
	}
}

func TestNewStoreRespectsInjectedGetenvWithoutTempPathSeam(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", "octogee-fleet")
	fileOnly := NewStore(dir, func(k string) string {
		if k == "OCTOGEE_FLEET_TOKEN_STORE" {
			return "file"
		}
		return ""
	})
	if fileOnly.Keyring != nil {
		t.Fatalf("expected nil keyring when OCTOGEE_FLEET_TOKEN_STORE=file, got %T", fileOnly.Keyring)
	}

	t.Setenv("OCTOGEE_FLEET_TOKEN_STORE", "file")
	noop := func(string, []string, []byte) ([]byte, []byte, int, error) { return nil, nil, 0, nil }
	found := func(bin string) (string, error) { return bin, nil }
	if kr := newKeyring("darwin", found, func(string) string { return "" }, noop); kr == nil {
		t.Fatal("expected injected getenv to override process os.Getenv")
	}
	if kr := newKeyring("darwin", found, func(k string) string {
		if k == "OCTOGEE_FLEET_TOKEN_STORE" {
			return "file"
		}
		return ""
	}, noop); kr != nil {
		t.Fatalf("expected nil keyring when injected getenv sets file, got %T", kr)
	}
}

func TestPlatformKeyringSelection(t *testing.T) {
	noop := func(string, []string, []byte) ([]byte, []byte, int, error) { return nil, nil, 0, nil }
	found := func(bin string) (string, error) { return bin, nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	withDBus := func(k string) string {
		if k == "DBUS_SESSION_BUS_ADDRESS" {
			return "unix:path=/run/user/1000/bus"
		}
		return ""
	}
	noEnv := func(string) string { return "" }

	if kr := platformKeyring("darwin", found, noEnv, noop); kr == nil {
		t.Fatal("expected macOS keyring when /usr/bin/security exists")
	}
	if kr := platformKeyring("darwin", missing, noEnv, noop); kr != nil {
		t.Fatalf("expected nil on darwin without security binary, got %T", kr)
	}
	if kr := platformKeyring("linux", found, withDBus, noop); kr == nil {
		t.Fatal("expected secret-tool keyring on linux with DBUS_SESSION_BUS_ADDRESS")
	}
	if kr := platformKeyring("linux", found, noEnv, noop); kr != nil {
		t.Fatalf("expected nil on headless linux without DBUS_SESSION_BUS_ADDRESS, got %T", kr)
	}
	if kr := platformKeyring("linux", missing, withDBus, noop); kr != nil {
		t.Fatalf("expected nil on linux without secret-tool, got %T", kr)
	}
	if kr := platformKeyring("windows", found, withDBus, noop); kr != nil {
		t.Fatalf("expected nil on unsupported OS, got %T", kr)
	}
}
