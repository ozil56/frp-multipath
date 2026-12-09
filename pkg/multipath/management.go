package multipath

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	"time"
)

const maxManagedTargets = 128
const managementAPI = "/api/multi-relay"

type relaySnapshot struct {
	quicTLS, tcpTLS       *tls.Config
	partners, credentials map[string]string
}

type ManagementConfig struct {
	StateFile     string           `json:"stateFile"`
	ControllerURL string           `json:"controllerURL,omitempty"`
	Peers         []ManagementPeer `json:"peers,omitempty"`
}

type ManagementPeer struct {
	URL      string `json:"url"`
	User     string `json:"user"`
	Password string `json:"password"`
}

type managedTarget struct {
	Name       string `json:"name"`
	Credential string `json:"credential"`
	Synced     bool   `json:"synced"`
}

type relayManagement struct {
	base   ServerConfig
	active atomic.Pointer[relaySnapshot]
	mu     sync.Mutex
	rows   []managedTarget
	client *http.Client
}

var (
	errTargetExists = errors.New("target already exists in the relay configuration")
	errTargetLimit  = errors.New("managed target limit reached")
	errPeerSync     = errors.New("a peer relay could not be updated; retry with the same target name")
)

func parsePeerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("multi-relay peer URL must be an HTTPS origin")
	}
	return u, nil
}

func validateManagement(cfg *ManagementConfig) error {
	if !filepath.IsAbs(cfg.StateFile) || len(cfg.Peers) > 8 || (cfg.ControllerURL != "" && len(cfg.Peers) != 0) {
		return errors.New("invalid multi-relay management configuration")
	}
	parent, err := os.Stat(filepath.Dir(cfg.StateFile))
	if err != nil || !parent.IsDir() || (runtime.GOOS != "windows" && parent.Mode().Perm()&0o077 != 0) {
		return errors.New("multi-relay management state requires a private directory")
	}
	if cfg.ControllerURL != "" {
		if _, err := parsePeerURL(cfg.ControllerURL); err != nil {
			return err
		}
	}
	seen := make(map[string]bool)
	for _, peer := range cfg.Peers {
		u, err := parsePeerURL(peer.URL)
		if err != nil || peer.User == "" || peer.Password == "" || seen[strings.ToLower(u.Host)] {
			return errors.New("invalid or duplicate multi-relay peer")
		}
		seen[strings.ToLower(u.Host)] = true
	}
	return nil
}

func openManagement(base ServerConfig, tc *tls.Config) (*relayManagement, error) {
	if err := validateManagement(base.Management); err != nil {
		return nil, err
	}
	m := &relayManagement{base: base, client: &http.Client{Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	file := base.Management.StateFile
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		m.active.Store(makeRelaySnapshot(tc, base.partners, base.credentials))
		return m, nil
	}
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) || info.Size() > 65536 {
		return nil, errors.New("invalid multi-relay management state file")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := decodeOne(f, &m.rows); err != nil {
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

func (m *relayManagement) create(ctx context.Context, name string) (managedTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isStatic(name) {
		return managedTarget{}, errTargetExists
	}
	index := m.find(name)
	if index < 0 {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return managedTarget{}, err
		}
		row := managedTarget{Name: name, Credential: hex.EncodeToString(secret[:]), Synced: len(m.base.Management.Peers) == 0}
		if err := m.commit(append(slices.Clone(m.rows), row)); err != nil {
			return managedTarget{}, err
		}
		index = len(m.rows) - 1
	}
	row := m.rows[index]
	if row.Synced {
		return row, nil
	}
	for _, peer := range m.base.Management.Peers {
		if err := m.send(ctx, peer, row); err != nil {
			return managedTarget{}, errPeerSync
		}
	}
	next := slices.Clone(m.rows)
	row.Synced = true
	next[index] = row
	if err := m.commit(next); err != nil {
		return managedTarget{}, err
	}
	return row, nil
}

func (m *relayManagement) send(ctx context.Context, peer ManagementPeer, row managedTarget) error {
	body, err := json.Marshal(row)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(peer.URL, "/")+managementAPI+"/import", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(peer.User, peer.Password)
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("peer returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (m *relayManagement) accept(row managedTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isStatic(row.Name) {
		return errTargetExists
	}
	if i := m.find(row.Name); i >= 0 {
		if m.rows[i].Credential == row.Credential {
			return nil
		}
		return errTargetExists
	}
	row.Synced = true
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
		state := "pending"
		if row.Synced {
			state = "ready"
		}
		rows = append(rows, targetView{row.Name, state})
	}
	return struct {
		ControllerURL string       `json:"controllerURL,omitempty"`
		Targets       []targetView `json:"targets"`
	}{m.base.Management.ControllerURL, rows}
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
	follower := m.base.Management.ControllerURL != ""
	var err error
	switch {
	case r.URL.Path == managementAPI && !follower:
		var input struct {
			Name string `json:"name"`
		}
		if decodeOne(limited, &input) != nil || !targetName.MatchString(input.Name) {
			http.Error(w, "Use 1–64 letters, digits, underscores or hyphens", http.StatusBadRequest)
			return
		}
		var result managedTarget
		result, err = m.create(r.Context(), input.Name)
		if err == nil {
			writeManagementJSON(w, result)
			return
		}
	case r.URL.Path == managementAPI+"/import" && follower:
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
	if errors.Is(err, errPeerSync) {
		http.Error(w, err.Error(), http.StatusBadGateway)
	} else if errors.Is(err, errTargetExists) || errors.Is(err, errTargetLimit) {
		http.Error(w, err.Error(), http.StatusConflict)
	} else {
		http.Error(w, "Could not save target", http.StatusInternalServerError)
	}
}
