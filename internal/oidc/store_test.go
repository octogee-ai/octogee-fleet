package oidc

import (
	"encoding/hex"
	"encoding/json"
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

func TestStoreUsesKeyringAndRemovesStalePlaintextFile(t *testing.T) {
	kr := &memoryKeyring{}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(store.Dir, "prod.json")
	if err := os.WriteFile(legacyPath, []byte(`{"idToken":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.Save("prod", Session{IDToken: "fresh-id", RefreshToken: "fresh-refresh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected legacy plaintext file to be removed, got %v", err)
	}
	session, found, err := store.Load("prod")
	if err != nil || !found || session.IDToken != "fresh-id" || session.RefreshToken != "fresh-refresh" {
		t.Fatalf("session %+v, found %v, err %v", session, found, err)
	}
	if err := store.Delete("prod"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Load("prod"); err != nil || found {
		t.Fatalf("expected deleted session, found %v, err %v", found, err)
	}
}

func TestStoreFallsBackToPrivateFileWhenKeyringUnavailable(t *testing.T) {
	kr := &memoryKeyring{unavailable: true}
	store := Store{Dir: filepath.Join(t.TempDir(), "state", "octogee-fleet"), Keyring: kr}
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

func TestMacOSKeyringUsesStdinWithoutSecretInArgvAndDecodesHex(t *testing.T) {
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

	payload, _ := json.Marshal(Session{IDToken: "secret-id", RefreshToken: "secret-refresh"})
	if err := kr.Save("octogee-fleet", "prod", payload); err != nil {
		t.Fatal(err)
	}
	for _, arg := range calls[0] {
		if strings.Contains(arg, "secret-id") || strings.Contains(arg, "secret-refresh") || strings.Contains(arg, hex.EncodeToString(payload)) {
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

	payload := []byte(`{"idToken":"linux-id","refreshToken":"linux-refresh"}`)
	if err := kr.Save("octogee-fleet", "prod", payload); err != nil {
		t.Fatal(err)
	}
	for _, arg := range lastArgs {
		if strings.Contains(arg, "linux-id") || strings.Contains(arg, "linux-refresh") {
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
