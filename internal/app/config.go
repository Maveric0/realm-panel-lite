package app

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is read from a JSON file. Nothing secret is compiled into the binary.
//
// One program, two roles:
//   - "panel" runs once, next to the database, behind a reverse proxy that
//     terminates HTTPS. It serves the website and keeps the DNS records.
//   - "agent" runs on every forwarding server. It drives the local gost with
//     the rules it gets from the panel and reports traffic back.
type Config struct {
	Role        string   `json:"role"`         // "panel" or "agent"
	Domain      string   `json:"domain"`       // panel domain, e.g. panel.example.com
	Listen      string   `json:"listen"`       // panel: plain HTTP for the reverse proxy
	AdminEmails []string `json:"admin_emails"` // these accounts are administrators
	StateDir    string   `json:"state_dir"`

	// AgentToken: shared secret the agents use to talk to the panel.
	AgentToken string `json:"agent_token"`
	PanelURL   string `json:"panel_url"` // agent: e.g. https://panel.example.com

	// Regions (codes like "hk", see regionList). Agent: Region is where this
	// server is; it is sent to the panel with every report. Panel: a server's
	// region is what an admin chose, else the Region its agent sends, else
	// DefaultRegion.
	DefaultRegion string `json:"default_region"`
	Region        string `json:"region"`

	DB struct {
		Gate     string `json:"gate"`      // host:port of realm-dbgate (mutual TLS)
		GateName string `json:"gate_name"` // server name in the gate certificate
		CA       string `json:"ca"`
		Cert     string `json:"cert"`
		Key      string `json:"key"`
		User     string `json:"user"`
		Password string `json:"password"`
		Name     string `json:"name"`
		Plain    string `json:"plain"` // MySQL host:port, connected to directly (the usual setup); empty = through realm-dbgate
	} `json:"db"`

	SecretKey string `json:"secret_key"` // base64, 32 bytes; encrypts stored secrets, signs probe page logins
	CFToken   string `json:"cf_token"`

	Gost struct {
		API          string `json:"api"`
		User         string `json:"user"`
		PasswordFile string `json:"password_file"`
		ConfigFile   string `json:"config_file"`
	} `json:"gost"`

	PortMin       int    `json:"port_min"`
	PortMax       int    `json:"port_max"`
	ReservedPorts string `json:"reserved_ports"` // ports no rule may use, e.g. "8080,30000-30010"; none by default
	HealthPort    int    `json:"health_port"`
	CapacityMbps  int    `json:"capacity_mbps"` // agent: the server's bandwidth limit in Mbps; 0 = not set, no load shedding
	ServerName    string `json:"server_name"`
	// Agent: the ports outgoing connections use, for the port use figure;
	// 0 = the kernel's net.ipv4.ip_local_port_range.
	EphemeralMin int `json:"ephemeral_min"`
	EphemeralMax int `json:"ephemeral_max"`

	// This machine's public addresses are looked up online (ip.sb) every 20
	// seconds. PublicIP4/PublicIP6 fix an address instead, for a host whose
	// address never changes or where the lookup is blocked; PublicIP6
	// "none" means the host has no IPv6.
	PublicIP4 string `json:"public_ip4"`
	PublicIP6 string `json:"public_ip6"`
	// Agent: ServerID names this server to the panel; empty means
	// /etc/machine-id, which servers cloned from one image share.
	// install-agent.sh writes a random one and keeps it on upgrades.
	ServerID string `json:"server_id"`
	// Agent: NoKill skips closing a removed rule's open connections, for a
	// host where the agent lacks CAP_NET_ADMIN.
	NoKill bool `json:"no_kill"`
	// Agent: NoGFWCheck turns off the check whether this server's IPv4 and
	// IPv6 are blocked from mainland China.
	NoGFWCheck bool `json:"no_gfw_check"`

	// Test hooks
	NoDNS             bool `json:"no_dns"`              // panel: never touch the DNS records
	TestAllowLoopback bool `json:"test_allow_loopback"` // local tests only: allow 127.0.0.1 targets

	secret   []byte
	reserved [][2]int
}

func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	defi := func(i *int, v int) {
		if *i == 0 {
			*i = v
		}
	}
	def(&c.Listen, "127.0.0.1:18460")
	def(&c.StateDir, "/var/lib/realm-panel")
	def(&c.DB.Name, "realm_panel")
	def(&c.DB.GateName, "realm-dbgate")
	def(&c.Gost.API, "127.0.0.1:18080")
	def(&c.Gost.User, "panel")
	def(&c.Gost.PasswordFile, "/etc/realm-panel/gost-api.pass")
	def(&c.Gost.ConfigFile, "/var/lib/realm-panel/gost.json")
	defi(&c.PortMin, 10001)
	defi(&c.PortMax, 55000)
	defi(&c.HealthPort, 9999)
	def(&c.DefaultRegion, "hk")
	if c.ServerName == "" {
		h, _ := os.Hostname()
		c.ServerName = h
	}
	if len(c.AgentToken) < 32 {
		return nil, errors.New("config: agent_token must be at least 32 characters")
	}
	switch c.Role {
	case "panel":
		if c.Domain == "" {
			return nil, errors.New("config: domain is required")
		}
		c.secret, err = base64.StdEncoding.DecodeString(c.SecretKey)
		if err != nil || len(c.secret) != 32 {
			return nil, errors.New("config: secret_key must be 32 bytes, base64")
		}
		if !validRegion(c.DefaultRegion) {
			return nil, errors.New("config: default_region must be a region code like hk")
		}
	case "agent":
		u, err := url.Parse(c.PanelURL)
		if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && c.TestAllowLoopback)) || u.Host == "" {
			return nil, errors.New("config: panel_url must be an https:// address")
		}
		c.PanelURL = strings.TrimRight(c.PanelURL, "/")
		c.Region = strings.ToLower(strings.TrimSpace(c.Region))
		if c.Region != "" && !validRegion(c.Region) {
			return nil, errors.New("config: region must be a region code like hk (or left out)")
		}
	default:
		return nil, errors.New(`config: role must be "panel" or "agent"`)
	}
	for _, part := range strings.Split(c.ReservedPorts, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, ok := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(lo)
		b := a
		var err2 error
		if ok {
			b, err2 = strconv.Atoi(hi)
		}
		if err1 != nil || err2 != nil || b < a {
			return nil, fmt.Errorf("config: bad reserved port %q", part)
		}
		c.reserved = append(c.reserved, [2]int{a, b})
	}
	return c, nil
}

func (c *Config) IsAdmin(email string) bool {
	for _, e := range c.AdminEmails {
		if strings.EqualFold(strings.TrimSpace(e), email) {
			return true
		}
	}
	return false
}

func (c *Config) PortReserved(p int) bool {
	if p == c.HealthPort {
		return true
	}
	for _, r := range c.reserved {
		if p >= r[0] && p <= r[1] {
			return true
		}
	}
	return false
}
