package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fatedier/frp/pkg/multipath"
	"github.com/pelletier/go-toml/v2"
)

type releaseConfig struct {
	Version int               `json:"version" toml:"version"`
	Relays  []multipath.Relay `json:"relays" toml:"relays"`
	CAFile  string            `json:"caFile,omitempty" toml:"caFile,omitempty"`
	CAPEM   string            `json:"caPem,omitempty" toml:"caPem,omitempty"`
	Log     endpointLogConfig `json:"log,omitempty" toml:"log,omitempty"`
	Targets []targetConfig    `json:"targets" toml:"targets"`
}
type endpointLogConfig struct {
	To string `json:"to,omitempty" toml:"to,omitempty"`
}

type targetConfig struct {
	Name       string `json:"name" toml:"name"`
	Role       string `json:"role" toml:"role"`
	Local      string `json:"local" toml:"local"`
	ProbeLocal string `json:"probeLocal,omitempty" toml:"probeLocal,omitempty"`
	CertFile   string `json:"certFile,omitempty" toml:"certFile,omitempty"`
	KeyFile    string `json:"keyFile,omitempty" toml:"keyFile,omitempty"`
	Credential string `json:"credential,omitempty" toml:"credential,omitempty"`
}

func readPanelConfig(path string) (releaseConfig, []byte, error) {
	var cfg releaseConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, nil, err
	}
	if isTOML(path) {
		err = toml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))).DisallowUnknownFields().Decode(&cfg)
		return cfg, data, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err == nil && dec.Decode(new(any)) != io.EOF {
		err = errors.New("配置文件包含多余内容")
	}
	return cfg, data, err
}
func isTOML(path string) bool { return strings.EqualFold(filepath.Ext(path), ".toml") }

func adjacentConfig(exe string) string {
	path := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".toml"
	if _, err := os.Stat(path); os.IsNotExist(err) {
		legacy := filepath.Join(filepath.Dir(exe), "config.json")
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return path
}

func marshalPanelConfig(path string, cfg releaseConfig) ([]byte, error) {
	if isTOML(path) {
		return toml.Marshal(cfg)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	return append(b, '\n'), err
}

func validAddress(s string, loopback bool) error {
	host, p, err := net.SplitHostPort(s)
	port, e := strconv.Atoi(p)
	if err != nil || host == "" || e != nil || port < 1 || port > 65535 || strings.ContainsAny(host, " \t\r\n") {
		return fmt.Errorf("无效的主机和端口 %q", s)
	}
	if loopback && !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("本机端口只允许数值回环地址 %q", s)
	}
	return nil
}
func validateLayout(cfg releaseConfig) error {
	if cfg.Version != 1 || len(cfg.Targets) == 0 || len(cfg.Relays) == 0 {
		return errors.New("请填写 version=1、至少一个目标和一台 frps")
	}
	if cfg.Log.To != "" && !strings.EqualFold(filepath.Ext(cfg.Log.To), ".log") {
		return errors.New("log.to 必须指向扩展名为 .log 的文件")
	}
	if cfg.CAFile != "" && cfg.CAPEM != "" {
		return errors.New("caFile 和 caPem 请选择一项")
	}
	names := map[string]bool{}
	hosts := map[string]bool{}
	for _, r := range cfg.Relays {
		if r.Name == "" || strings.Contains(r.Name, "/") || names[r.Name] {
			return fmt.Errorf("中继名重复或为空：%q", r.Name)
		}
		names[r.Name] = true
		for _, x := range []struct{ p, a string }{{"quic", r.Address}, {"tcp", r.TCPAddress}} {
			if x.p == "tcp" && x.a == "" {
				continue
			}
			if err := validAddress(x.a, false); err != nil {
				return err
			}
			key := x.p + "/" + strings.ToLower(x.a)
			if hosts[key] {
				return fmt.Errorf("重复的中继地址 %s", x.a)
			}
			hosts[key] = true
		}
	}
	locals := map[string]bool{}
	targets := map[string]bool{}
	credentials := map[string]bool{}
	for _, t := range cfg.Targets {
		if t.Name == "" || targets[t.Name] || (t.Role != "ingress" && t.Role != "backend") {
			return fmt.Errorf("目标名称或角色无效：%q", t.Name)
		}
		targets[t.Name] = true
		if t.Credential != "" {
			if err := multipath.ValidateCredential(t.Name, t.Credential); err != nil {
				return fmt.Errorf("%s: %w", t.Name, err)
			}
			if t.CertFile != "" || t.KeyFile != "" || credentials[t.Credential] {
				return fmt.Errorf("%s: 请为每个目标设置独立的共享密钥", t.Name)
			}
			credentials[t.Credential] = true
		} else if t.CertFile == "" || t.KeyFile == "" || cfg.CAFile == "" {
			return fmt.Errorf("%s: 请在目标中填写 credential", t.Name)
		}
		if cfg.CAFile != "" || cfg.CAPEM != "" {
			for _, r := range cfg.Relays {
				if r.ServerName == "" {
					return fmt.Errorf("%s: 使用 CA 时中继必须填写 serverName", r.Name)
				}
			}
		}
		if err := validAddress(t.Local, true); err != nil {
			return err
		}
		if t.Role == "backend" && t.ProbeLocal != "" {
			return errors.New("只有访问端可设置回显诊断入口")
		}
		if t.Role == "ingress" {
			for _, addr := range []string{t.Local, t.ProbeLocal} {
				if addr == "" {
					continue
				}
				if err := validAddress(addr, true); err != nil {
					return err
				}
				normalized, _ := net.ResolveTCPAddr("tcp", addr)
				if locals[normalized.String()] {
					return fmt.Errorf("监听地址重复 %s", addr)
				}
				locals[normalized.String()] = true
			}
		}
	}
	return nil
}
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".frp-write-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return commitConfig(name, path)
}
func savePanelConfig(path string, initial []byte, next releaseConfig) error {
	if err := validateLayout(next); err != nil {
		return err
	}
	unlock, err := exclusiveLock(path + ".edit.lock")
	if err != nil {
		return err
	}
	defer unlock()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !bytes.Equal(initial, data) {
		return errors.New("配置已由其他窗口修改，请重新打开设置")
	}
	b, err := marshalPanelConfig(path, next)
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}
