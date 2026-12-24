package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type port struct {
	Port      int      `json:"port"`
	Proto     string   `json:"proto"`
	App       string   `json:"app"`
	Kind      string   `json:"kind"` // container, stopped, process, unknown
	State     string   `json:"state,omitempty"`
	Image     string   `json:"image,omitempty"`
	Stack     string   `json:"stack,omitempty"`
	Inner     int      `json:"inner,omitempty"`   // port inside the container
	HostNet   bool     `json:"hostNet,omitempty"` // container uses the host's network
	Addrs     []string `json:"addrs"`
	Shared    []string `json:"shared,omitempty"` // containers using this one's network
	Conflict  string   `json:"conflict,omitempty"`
	Temporary bool     `json:"temporary,omitempty"`
}

type result struct {
	Ports    []*port  `json:"ports"`
	Warnings []string `json:"warnings"`
	Partial  bool     `json:"partial"` // some used ports may be missing
}

type container struct {
	ID         string `json:"Id"`
	Names      []string
	Image      string
	State      string
	Labels     map[string]string
	HostConfig struct{ NetworkMode string }
	Ports      []struct {
		IP                      string
		PrivatePort, PublicPort int
		Type                    string
	}
}

func (c *container) name() string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	return c.ID[:min(12, len(c.ID))]
}

type binding struct {
	port, inner int
	proto, ip   string
}

type socket struct {
	port         int
	proto, inode string
}

type owner struct {
	name, container string
	at              time.Time
}

type scanner struct {
	http     *http.Client
	base     string
	bindings map[string][]binding // stopped containers' configured ports, which never change
	owners   map[socket]owner
}

func newScanner(host string) *scanner {
	s := &scanner{base: "http://docker", bindings: map[string][]binding{}, owners: map[socket]owner{}}
	tr := &http.Transport{DisableKeepAlives: true}
	if path, ok := strings.CutPrefix(host, "unix://"); ok {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}
	} else {
		s.base = "http://" + strings.TrimPrefix(strings.TrimPrefix(host, "tcp://"), "http://")
	}
	s.http = &http.Client{Transport: tr, Timeout: 10 * time.Second}
	return s
}

// get is the only way nextport talks to Docker, and it only reads.
func (s *scanner) get(path string, v any) error {
	r, err := s.http.Get(s.base + path)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		io.Copy(io.Discard, r.Body)
		return fmt.Errorf("Docker answered %s", r.Status)
	}
	return json.NewDecoder(r.Body).Decode(v)
}

// configured returns the host ports a stopped container will take when it starts.
func (s *scanner) configured(id string) ([]binding, error) {
	if b, ok := s.bindings[id]; ok {
		return b, nil
	}
	var d struct {
		HostConfig struct {
			PortBindings map[string][]struct{ HostIp, HostPort string }
		}
	}
	if err := s.get("/containers/"+id+"/json", &d); err != nil {
		return nil, err
	}
	out := []binding{}
	for k, list := range d.HostConfig.PortBindings {
		in, proto, _ := strings.Cut(k, "/")
		inner, _ := strconv.Atoi(in)
		for _, b := range list {
			x, err := parseSpan(b.HostPort)
			if err != nil {
				continue // empty means Docker picks one at start
			}
			for p := x.lo; p <= x.hi; p++ {
				out = append(out, binding{p, inner, proto, b.HostIp})
			}
		}
	}
	s.bindings[id] = out
	return out, nil
}

func (s *scanner) run() *result {
	res := &result{Ports: []*port{}, Warnings: []string{}}
	var list []container
	if err := s.get("/containers/json?all=1", &list); err != nil {
		res.Partial = true
		res.Warnings = append(res.Warnings, "Can't read containers from Docker: "+err.Error()+".")
	}

	byID := map[string]*container{}
	shared := map[string][]string{}
	for i := range list {
		c := &list[i]
		byID[c.ID] = c
		if id, ok := strings.CutPrefix(c.HostConfig.NetworkMode, "container:"); ok {
			shared[id] = append(shared[id], c.name())
		}
	}
	for id := range s.bindings {
		if byID[id] == nil {
			delete(s.bindings, id)
		}
	}

	rows := map[string]*port{}
	add := func(p port, key, ip string) {
		k := fmt.Sprint(p.Port, "/", p.Proto, "/", p.Kind, "/", key)
		r := rows[k]
		if r == nil {
			r = &p
			rows[k] = r
			res.Ports = append(res.Ports, r)
		}
		if ip == "" || ip == "::" {
			ip = "0.0.0.0"
		}
		if !slices.Contains(r.Addrs, ip) {
			r.Addrs = append(r.Addrs, ip)
		}
	}
	from := func(c *container, kind string) port {
		return port{App: c.name(), Kind: kind, State: c.State, Image: c.Image,
			Stack: c.Labels["com.docker.compose.project"], Shared: shared[c.ID]}
	}

	taken := map[string]bool{} // published by Docker, so docker-proxy's sockets can be skipped
	for i := range list {
		c := &list[i]
		if c.State == "running" || c.State == "paused" {
			for _, b := range c.Ports {
				if b.PublicPort == 0 {
					continue
				}
				p := from(c, "container")
				p.Port, p.Inner, p.Proto = b.PublicPort, b.PrivatePort, b.Type
				add(p, c.ID, b.IP)
				taken[fmt.Sprint(b.PublicPort, b.Type)] = true
			}
			continue
		}
		bs, err := s.configured(c.ID)
		if err != nil {
			res.Partial = true
			res.Warnings = append(res.Warnings, "Can't read the ports of stopped container "+c.name()+": "+err.Error()+".")
		}
		for _, b := range bs {
			p := from(c, "stopped")
			p.Port, p.Inner, p.Proto = b.port, b.inner, b.proto
			add(p, c.ID, b.ip)
		}
	}

	if os.Getpid() == 1 { // our own PID namespace, so /proc shows only this container
		res.Partial = true
		res.Warnings = append(res.Warnings, `Only Docker's published ports are visible. Add pid: host to the compose file to see everything else on this machine.`)
	} else {
		s.addHost(res, add, from, byID, taken)
	}

	live := map[string]string{}
	for _, p := range res.Ports {
		if p.Kind != "stopped" {
			live[fmt.Sprint(p.Port, p.Proto)] = p.App
		}
	}
	for _, p := range res.Ports {
		if p.Kind == "stopped" {
			p.Conflict = live[fmt.Sprint(p.Port, p.Proto)]
		}
	}
	sort.SliceStable(res.Ports, func(i, j int) bool {
		a, b := res.Ports[i], res.Ports[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Proto != b.Proto {
			return a.Proto < b.Proto
		}
		return a.Kind < b.Kind
	})
	return res
}

// addHost adds listeners that Docker didn't publish: host programs and host-network containers.
func (s *scanner) addHost(res *result, add func(port, string, string), from func(*container, string) port,
	byID map[string]*container, taken map[string]bool) {
	socks := map[socket][]string{}
	for _, f := range []string{"tcp", "tcp6", "udp", "udp6"} {
		if err := readSockets(f, socks); err != nil && !(os.IsNotExist(err) && strings.HasSuffix(f, "6")) {
			res.Partial = true
			res.Warnings = append(res.Warnings, "Can't read this machine's open ports: "+err.Error()+".")
			return
		}
	}
	for k := range s.owners {
		if _, ok := socks[k]; !ok {
			delete(s.owners, k)
		}
	}
	want := map[string][]socket{}
	for k := range socks {
		if taken[fmt.Sprint(k.port, k.proto)] {
			continue
		}
		o, ok := s.owners[k]
		// Kernel sockets such as WireGuard never have an owner, so don't look again every time.
		if !ok || (o.name == "" && time.Since(o.at) > 10*time.Minute) {
			want[k.inode] = append(want[k.inode], k)
		}
	}
	if len(want) > 0 {
		if denied := s.findOwners(want); denied && len(want) > 0 {
			res.Warnings = append(res.Warnings, "Some program names are hidden from nextport. Check that cap_add and security_opt from the compose file are in place.")
		} else {
			for _, ks := range want {
				for _, k := range ks {
					s.owners[k] = owner{at: time.Now()}
				}
			}
		}
	}
	lo, hi := ephemeral()
	for k, ips := range socks {
		if taken[fmt.Sprint(k.port, k.proto)] {
			continue
		}
		o := s.owners[k]
		p := port{App: o.name, Kind: "process"}
		if c := byID[o.container]; c != nil {
			p = from(c, "container")
			p.HostNet = true
		} else if o.name == "" {
			p.Kind = "unknown"
		}
		p.Port, p.Proto = k.port, k.proto
		p.Temporary = k.proto == "udp" && p.Kind != "unknown" && k.port >= lo && k.port <= hi
		for _, ip := range ips {
			add(p, p.App, ip)
		}
	}
}

// readSockets collects listening TCP and unconnected UDP sockets from the host's network.
// PID 1 is the host's init because the container runs with pid: host.
func readSockets(file string, out map[socket][]string) error {
	f, err := os.Open("/proc/1/net/" + file)
	if err != nil {
		return err
	}
	defer f.Close()
	proto, state := strings.TrimSuffix(file, "6"), "0A"
	if proto == "udp" {
		state = "07"
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) < 10 || c[3] != state {
			continue
		}
		h, ps, _ := strings.Cut(c[1], ":")
		n, err := strconv.ParseUint(ps, 16, 16)
		if err != nil || n == 0 {
			continue
		}
		k := socket{int(n), proto, c[9]}
		out[k] = append(out[k], hexIP(h))
	}
	return sc.Err()
}

// hexIP decodes the kernel's little-endian 32-bit words.
func hexIP(h string) string {
	b, err := hex.DecodeString(h)
	if err != nil || len(b)%4 != 0 {
		return ""
	}
	for i := 0; i < len(b); i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	a, ok := netip.AddrFromSlice(b)
	if !ok {
		return ""
	}
	return a.Unmap().String()
}

var cgroupID = regexp.MustCompile(`[0-9a-f]{64}`)

// findOwners walks open files until every wanted socket has a program, removing the ones it finds.
func (s *scanner) findOwners(want map[string][]socket) (denied bool) {
	d, err := os.Open("/proc")
	if err != nil {
		return true
	}
	pids, _ := d.Readdirnames(-1)
	d.Close()
	pids = append(pids, "1") // systemd holds sockets for others, so ask it last
	for i, pid := range pids {
		if pid[0] < '0' || pid[0] > '9' || (pid == "1" && i < len(pids)-1) {
			continue
		}
		dir := "/proc/" + pid
		f, err := os.Open(dir + "/fd")
		if err != nil {
			denied = denied || os.IsPermission(err)
			continue
		}
		fds, err := f.Readdirnames(-1)
		f.Close()
		denied = denied || os.IsPermission(err)
		var o *owner
		for _, fd := range fds {
			l, err := os.Readlink(dir + "/fd/" + fd)
			if err != nil {
				denied = denied || os.IsPermission(err)
				if os.IsPermission(err) {
					break
				}
				continue
			}
			inode, ok := strings.CutPrefix(l, "socket:[")
			if !ok {
				continue
			}
			inode = strings.TrimSuffix(inode, "]")
			ks, ok := want[inode]
			if !ok {
				continue
			}
			if o == nil {
				comm, _ := os.ReadFile(dir + "/comm")
				cg, _ := os.ReadFile(dir + "/cgroup")
				o = &owner{name: strings.TrimSpace(string(comm)), container: cgroupID.FindString(string(cg)), at: time.Now()}
			}
			for _, k := range ks {
				s.owners[k] = *o
			}
			delete(want, inode)
			if len(want) == 0 {
				return denied
			}
		}
	}
	return denied
}

func ephemeral() (int, int) {
	b, _ := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	lo, hi := 32768, 60999
	fmt.Sscan(string(b), &lo, &hi)
	return lo, hi
}
