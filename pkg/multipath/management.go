package multipath

import (
	"bytes"
	"context"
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
const maxManagementStateSize = 65536
const managementAPI = "/api/multi-relay"

type relaySnapshot struct {
	quicTLS, tcpTLS       *tls.Config
	partners, credentials map[string]string
	leases                map[string]*targetLease
}

type targetLease struct {
	context.Context
	cancel                    context.CancelFunc
	visits                    visitGate
	quicVisitors, tcpVisitors visitRegistry
}

type relayRole struct {
	slot  string
	lease *targetLease
}

func (s *relaySnapshot) role(slot string) relayRole {
	return relayRole{slot: slot, lease: s.leases[slot]}
}

// Use a new pairing generation when a target name or key changes. Old paths
// cannot pair with new paths, even while their sockets are being closed.
func (s *relaySnapshot) retainLeases(previous *relaySnapshot) {
	s.leases = make(map[string]*targetLease, 2*len(s.credentials))
	for name, credential := range s.credentials {
		ingress := credentialSlot(name, "ingress")
		lease := previous.leases[ingress]
		if lease == nil || previous.credentials[name] != credential {
			ctx, cancel := context.WithCancel(context.Background())
			lease = &targetLease{Context: ctx, cancel: cancel}
		}
		s.leases[ingress] = lease
		s.leases[credentialSlot(name, "backend")] = lease
	}
}

func (r relayRole) onRevoke(closePath func()) func() bool {
	if r.lease == nil {
		return func() bool { return false }
	}
	return context.AfterFunc(r.lease.Context, closePath)
}

func (r relayRole) revoked() bool {
	return r.lease != nil && r.lease.Err() != nil
}

type ManagementConfig struct {
	StateFile string `json:"stateFile"`
}

type managedTarget struct {
	Name       string `json:"name"`
	Credential string `json:"credential"`
}

type managementState struct {
	Targets             []managedTarget `json:"targets"`
	DisabledFileTargets []string        `json:"disabledFileTargets,omitempty"`
}

type relayListenPorts struct {
	UDP int `json:"udp"`
	TCP int `json:"tcp,omitempty"`
}

type relayManagement struct {
	base   ServerConfig
	ports  relayListenPorts
	active atomic.Pointer[relaySnapshot]
	mu     sync.Mutex
	state  managementState
}

var (
	errTargetExists    = errors.New("target already exists on this relay")
	errTargetMissing   = errors.New("target not found on this relay")
	errFileIdentity    = errors.New("certificate identity targets are managed in the configuration file")
	errCredentialInUse = errors.New("another target on this relay already uses that credential")
	errTargetLimit     = errors.New("managed target limit reached")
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
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if info != nil {
		if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) || info.Size() > maxManagementStateSize {
			return nil, errors.New("invalid multi-relay management state file")
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		// Previous releases stored a plain list. Older rows may also include
		// a synchronization flag that has no effect on this relay.
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
			err = json.Unmarshal(data, &m.state.Targets)
		} else {
			err = decodeOne(bytes.NewReader(data), &m.state)
		}
		if err != nil {
			return nil, errors.New("invalid multi-relay management state")
		}
	}
	snapshot := makeRelaySnapshot(tc, base.partners, base.credentials)
	if info != nil {
		snapshot, err = m.snapshot(m.state)
		if err != nil {
			return nil, err
		}
	}
	snapshot.retainLeases(&relaySnapshot{})
	m.active.Store(snapshot)
	return m, nil
}

func (m *relayManagement) snapshot(state managementState) (*relaySnapshot, error) {
	// File-backed targets are filtered before merging dashboard changes. The
	// configuration file may be a systemd credential and is never rewritten.
	disabled := make(map[string]bool, len(state.DisabledFileTargets))
	for _, name := range state.DisabledFileTargets {
		if !targetName.MatchString(name) || disabled[name] {
			return nil, errors.New("invalid disabled file target")
		}
		disabled[name] = true
	}
	cfg := m.base
	cfg.Pairs = make([]EndpointPair, 0, len(m.base.Pairs)+len(state.Targets))
	for _, pair := range m.base.Pairs {
		if pair.Credential == "" || !disabled[pair.Name] {
			cfg.Pairs = append(cfg.Pairs, pair)
		}
	}
	if len(cfg.Pairs)+len(state.Targets) > len(m.base.Pairs)+maxManagedTargets {
		return nil, errTargetLimit
	}
	for _, row := range state.Targets {
		if err := ValidateCredential(row.Name, row.Credential); err != nil {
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

func (m *relayManagement) commit(state managementState) error {
	snapshot, err := m.snapshot(state)
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > maxManagementStateSize {
		return errTargetLimit
	}
	file := m.base.Management.StateFile
	temporary, err := os.CreateTemp(filepath.Dir(file), ".multi-relay-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, writeErr := temporary.Write(data)
	if err := errors.Join(writeErr, temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), file); err != nil {
		return err
	}
	previous := m.active.Load()
	snapshot.retainLeases(previous)
	m.state = state
	m.active.Store(snapshot)
	for name := range previous.credentials {
		slot := credentialSlot(name, "ingress")
		if lease := previous.leases[slot]; lease != snapshot.leases[slot] {
			lease.cancel()
		}
	}
	return nil
}

func (m *relayManagement) fileTarget(name string) (EndpointPair, bool) {
	for _, pair := range m.base.Pairs {
		if pair.Name == name && (pair.Credential == "" || !slices.Contains(m.state.DisabledFileTargets, name)) {
			return pair, true
		}
	}
	return EndpointPair{}, false
}

func (m *relayManagement) newTargetConflict(name, credential, previousName string) error {
	if name != previousName {
		_, inFile := m.fileTarget(name)
		if inFile || m.active.Load().credentials[name] != "" {
			return errTargetExists
		}
	}
	for other, secret := range m.active.Load().credentials {
		if other != previousName && subtle.ConstantTimeCompare([]byte(secret), []byte(credential)) == 1 {
			return errCredentialInUse
		}
	}
	return nil
}

func (m *relayManagement) create(name string) (managedTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, inFile := m.fileTarget(name); inFile {
		return managedTarget{}, errTargetExists
	}
	for _, row := range m.state.Targets {
		if row.Name == name {
			return row, nil
		}
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return managedTarget{}, err
	}
	row := managedTarget{Name: name, Credential: hex.EncodeToString(secret[:])}
	state := m.state
	state.Targets = append(slices.Clone(state.Targets), row)
	if err := m.commit(state); err != nil {
		return managedTarget{}, err
	}
	return row, nil
}

func (m *relayManagement) accept(row managedTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.active.Load().credentials[row.Name]; old != "" &&
		subtle.ConstantTimeCompare([]byte(old), []byte(row.Credential)) == 1 {
		return nil
	}
	if err := m.newTargetConflict(row.Name, row.Credential, ""); err != nil {
		return err
	}
	state := m.state
	state.Targets = append(slices.Clone(state.Targets), row)
	return m.commit(state)
}

// A nil replacement deletes the target. An empty replacement credential
// retains the current one. Each edit is a single on-disk transaction.
func (m *relayManagement) change(name string, replacement *managedTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.active.Load().credentials[name]
	_, inFile := m.fileTarget(name)
	if old == "" {
		if inFile {
			return errFileIdentity
		}
		return errTargetMissing
	}
	if replacement != nil {
		if replacement.Credential == "" {
			replacement.Credential = old
		}
		if replacement.Name == name && replacement.Credential == old {
			return nil
		}
		if err := m.newTargetConflict(replacement.Name, replacement.Credential, name); err != nil {
			return err
		}
	}
	state := m.state
	if inFile {
		state.DisabledFileTargets = append(slices.Clone(state.DisabledFileTargets), name)
	}
	state.Targets = slices.DeleteFunc(slices.Clone(state.Targets), func(row managedTarget) bool { return row.Name == name })
	if replacement != nil {
		state.Targets = append(state.Targets, *replacement)
	}
	return m.commit(state)
}

func (m *relayManagement) view() any {
	m.mu.Lock()
	defer m.mu.Unlock()
	type targetView struct {
		Name     string `json:"name"`
		Source   string `json:"source"`
		Editable bool   `json:"editable"`
	}
	rows := make([]targetView, 0, len(m.state.Targets)+len(m.base.Pairs))
	for _, pair := range m.base.Pairs {
		if pair.Name != "" && (pair.Credential == "" || !slices.Contains(m.state.DisabledFileTargets, pair.Name)) {
			rows = append(rows, targetView{pair.Name, "file", pair.Credential != ""})
		}
	}
	for _, row := range m.state.Targets {
		rows = append(rows, targetView{row.Name, "dashboard", true})
	}
	return struct {
		Targets []targetView     `json:"targets"`
		Ports   relayListenPorts `json:"ports"`
	}{rows, m.ports}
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
	if r.Method == http.MethodGet {
		if r.URL.Path == managementAPI {
			writeManagementJSON(w, m.view())
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, managementAPI+"/targets/")
		if ok && targetName.MatchString(name) {
			if credential := m.active.Load().credentials[name]; credential != "" {
				w.Header().Set("X-Content-Type-Options", "nosniff")
				writeManagementJSON(w, managedTarget{Name: name, Credential: credential})
				return
			}
		}
		http.NotFound(w, r)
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
	if media != "application/json" {
		http.Error(w, "JSON request required", http.StatusBadRequest)
		return
	}
	limited := http.MaxBytesReader(w, r.Body, 2048)
	defer limited.Close()
	var err error
	switch {
	case r.Method == http.MethodPost && r.URL.Path == managementAPI:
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
	case r.Method == http.MethodPost && r.URL.Path == managementAPI+"/import":
		var row managedTarget
		if !readTarget(w, limited, &row, false) {
			return
		}
		err = m.accept(row)
	case strings.HasPrefix(r.URL.Path, managementAPI+"/targets/"):
		name := strings.TrimPrefix(r.URL.Path, managementAPI+"/targets/")
		if !targetName.MatchString(name) {
			http.Error(w, "Invalid target", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPatch:
			var row managedTarget
			if !readTarget(w, limited, &row, true) {
				return
			}
			err = m.change(name, &row)
		case http.MethodDelete:
			err = m.change(name, nil)
		default:
			w.Header().Set("Allow", "PATCH, DELETE")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errTargetMissing):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errTargetExists), errors.Is(err, errTargetLimit), errors.Is(err, errCredentialInUse), errors.Is(err, errFileIdentity):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, "Could not save target", http.StatusInternalServerError)
	}
}

func readTarget(w http.ResponseWriter, r io.Reader, row *managedTarget, keepCredential bool) bool {
	if decodeOne(r, row) != nil || !targetName.MatchString(row.Name) {
		http.Error(w, "Use 1–64 letters, digits, underscores or hyphens for the target name", http.StatusBadRequest)
		return false
	}
	if !keepCredential || row.Credential != "" {
		if _, err := strongCredential(row.Credential); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return false
		}
	}
	return true
}
