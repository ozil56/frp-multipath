package multipath

import (
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const maxManagedTargets = 128
const managementAPI = "/api/multi-relay"

type relaySnapshot struct {
	quicTLS, tcpTLS       *tls.Config
	partners, credentials map[string]string
}

type ManagementConfig struct {
	StateFile string `json:"stateFile"`
}

type managedTarget struct {
	Name       string `json:"name"`
	Credential string `json:"credential"`
}

type relayManagement struct {
	base   ServerConfig
	active atomic.Pointer[relaySnapshot]
	mu     sync.Mutex
	rows   []managedTarget
}

var (
	errTargetExists = errors.New("target already exists in the relay configuration")
	errTargetLimit  = errors.New("managed target limit reached")
)

func validateManagement(cfg *ManagementConfig) error {
	if !filepath.IsAbs(cfg.StateFile) {
		return errors.New("invalid multi-relay management configuration")
	}
	parent, err := os.Stat(filepath.Dir(cfg.StateFile))
	if err != nil || !parent.IsDir() || (runtime.GOOS != "windows" && parent.Mode().Perm()&0o077 != 0) {
		return errors.New("multi-relay management state requires a private directory")
	}
	return nil
}

func openManagement(base ServerConfig, tc *tls.Config) (*relayManagement, error) {
	if err := validateManagement(base.Management); err != nil {
		return nil, err
	}
	m := &relayManagement{base: base}
	file := base.Management.StateFile
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		m.active.Store(makeRelaySnapshot(tc, base.partners, base.credentials))
		return m, nil
	}
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) || info.Size() > 65536 {
		return nil, errors.New("invalid multi-relay management state file")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	// Older state includes a synchronization flag. Every saved target was already local.
	if err := json.Unmarshal(data, &m.rows); err != nil {
		return nil, errors.New("invalid multi-relay management state")
	}
	snapshot, err := m.snapshot(m.rows)
	if err != nil {
		return nil, err
	}
	m.active.Store(snapshot)
	return m, nil
}

func (m *relayManagement) snapshot(rows []managedTarget) (*relaySnapshot, error) {
	if len(rows) > maxManagedTargets {
		return nil, errTargetLimit
	}
	cfg := m.base
	cfg.Pairs = slices.Clone(cfg.Pairs)
	for _, row := range rows {
		if _, err := strongCredential(row.Credential); err != nil {
			return nil, err
		}
		cfg.Pairs = append(cfg.Pairs, EndpointPair{Name: row.Name, Credential: row.Credential})
	}
	prepared, tc, err := prepareRelay(cfg)
	if err != nil {
		return nil, err
	}
	return makeRelaySnapshot(tc, prepared.partners, prepared.credentials), nil
}

func (m *relayManagement) commit(rows []managedTarget) error {
	snapshot, err := m.snapshot(rows)
	if err != nil {
		return err
	}
	file := m.base.Management.StateFile
	temporary, err := os.CreateTemp(filepath.Dir(file), ".multi-relay-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	writeErr := json.NewEncoder(temporary).Encode(rows)
	if err := errors.Join(writeErr, temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), file); err != nil {
		return err
	}
	m.rows = rows
	m.active.Store(snapshot)
	return nil
}

func (m *relayManagement) find(name string) int {
	return slices.IndexFunc(m.rows, func(row managedTarget) bool { return row.Name == name })
}

func (m *relayManagement) isStatic(name string) bool {
	return slices.ContainsFunc(m.base.Pairs, func(pair EndpointPair) bool { return pair.Name == name })
}

func (m *relayManagement) create(name string) (managedTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isStatic(name) {
		return managedTarget{}, errTargetExists
	}
	if i := m.find(name); i >= 0 {
		return m.rows[i], nil
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return managedTarget{}, err
	}
	row := managedTarget{Name: name, Credential: hex.EncodeToString(secret[:])}
	if err := m.commit(append(slices.Clone(m.rows), row)); err != nil {
		return managedTarget{}, err
	}
	return row, nil
}

func (m *relayManagement) accept(row managedTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, exists := m.active.Load().credentials[row.Name]; exists {
		if subtle.ConstantTimeCompare([]byte(old), []byte(row.Credential)) == 1 {
			return nil
		}
		return errTargetExists
	}
	return m.commit(append(slices.Clone(m.rows), row))
}

func (m *relayManagement) view() any {
	m.mu.Lock()
	defer m.mu.Unlock()
	type targetView struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	rows := make([]targetView, 0, len(m.rows)+len(m.base.Pairs))
	for _, pair := range m.base.Pairs {
		if pair.Name != "" {
			rows = append(rows, targetView{pair.Name, "configured"})
		}
	}
	for _, row := range m.rows {
		rows = append(rows, targetView{row.Name, "ready"})
	}
	return struct {
		Targets []targetView `json:"targets"`
	}{rows}
}

func decodeOne(r io.Reader, out any) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

func writeManagementJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}

func (m *relayManagement) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && r.URL.Path == managementAPI {
		writeManagementJSON(w, m.view())
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	origin := r.Header.Get("Origin")
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) || (u.Scheme != "https" && u.Scheme != "http") {
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}
	}
	if r.Method != http.MethodPost || media != "application/json" {
		http.Error(w, "JSON request required", http.StatusBadRequest)
		return
	}
	limited := http.MaxBytesReader(w, r.Body, 2048)
	defer limited.Close()
	var err error
	switch {
	case r.URL.Path == managementAPI:
		var input struct {
			Name string `json:"name"`
		}
		if decodeOne(limited, &input) != nil || !targetName.MatchString(input.Name) {
			http.Error(w, "Use 1–64 letters, digits, underscores or hyphens", http.StatusBadRequest)
			return
		}
		var result managedTarget
		result, err = m.create(input.Name)
		if err == nil {
			writeManagementJSON(w, result)
			return
		}
	case r.URL.Path == managementAPI+"/import":
		var row managedTarget
		if decodeOne(limited, &row) != nil || !targetName.MatchString(row.Name) {
			http.Error(w, "Invalid target", http.StatusBadRequest)
			return
		}
		if _, err := strongCredential(row.Credential); err != nil {
			http.Error(w, "Invalid credential", http.StatusBadRequest)
			return
		}
		err = m.accept(row)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	default:
		http.Error(w, "Operation unavailable on this relay", http.StatusForbidden)
		return
	}
	if errors.Is(err, errTargetExists) || errors.Is(err, errTargetLimit) {
		http.Error(w, err.Error(), http.StatusConflict)
	} else {
		http.Error(w, "Could not save target", http.StatusInternalServerError)
	}
}
