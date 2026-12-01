//go:build e2e

// Package e2e drives the phpipam2dns binary against the stack in compose.yml:
// phpIPAM changes go through its REST API, DNS state is read back from BIND.
package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/miekg/dns"
)

const (
	apiURL   = "http://127.0.0.1:18080/api"
	dnsAddr  = "127.0.0.2:53"
	dsn      = "phpipam:e2e-phpipam@tcp(127.0.0.1:33306)/phpipam"
	subnetID = 3 // 10.10.1.0/24 in the phpIPAM sample data
	// Changelog-path checks must finish before the daemon's second reconcile (reconcileEvery loops of >= 1 s).
	changelogWindow = 12 * time.Second
)

const configYAML = `dsn: ` + dsn + `
forward zones:
  e2e.test: &e2e
    server: 127.0.0.2
    algo: hmac-sha256
    keyname: e2ekey
    secret: s/PUG3h3AR0ECSM94g/UFXK7Qzxn/BZh4akUuvBhyAo=
reverse zones:
  1.10.10.in-addr.arpa: *e2e
`

func TestE2E(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Fixed IPs and zone contents: a reused stack fails later with misleading API or DNS errors.
	var rows int
	if err := db.QueryRow("SELECT COUNT(*) FROM ipaddresses").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatal("stale stack, recreate it: docker compose -f e2e/compose.yml down -v && docker compose -f e2e/compose.yml up -d --wait")
	}

	// ssl_code app: static code, phpIPAM writes no changelog row.
	code := ipam{app: "e2ecode", hdr: http.Header{"Token": {"e2e0code0e2e0code0e2e0code0e2e01"}}}
	// ssl_token app: user login, phpIPAM writes a changelog row like a UI change.
	user := login(t, "e2euser", "Admin", "ipamadmin")
	// Deleting the last address looks like an emptied table, which the reconcile refuses on purpose.
	code.create(t, "anchor.e2e.test", "10.10.1.10")

	t.Run("api changes are reconciled", func(t *testing.T) {
		id := code.create(t, "host-api.e2e.test", "10.10.1.20")
		if n := changelogRows(t, db, id); n != 0 {
			t.Fatalf("ssl_code wrote %d changelog rows, the reconcile path is not exercised", n)
		}
		runOnce(t, bin, dir)
		expectDNS(t, "host-api.e2e.test.", dns.TypeA, "10.10.1.20")
		expectDNS(t, "20.1.10.10.in-addr.arpa.", dns.TypePTR, "host-api.e2e.test.")

		code.update(t, id, map[string]any{"hostname": "host-api2.e2e.test"})
		runOnce(t, bin, dir)
		expectDNS(t, "host-api.e2e.test.", dns.TypeA)
		expectDNS(t, "host-api2.e2e.test.", dns.TypeA, "10.10.1.20")
		expectDNS(t, "20.1.10.10.in-addr.arpa.", dns.TypePTR, "host-api2.e2e.test.")

		// Deleted while phpipam2dns is stopped: only state.json remembers the record.
		code.delete(t, id)
		runOnce(t, bin, dir)
		expectDNS(t, "host-api2.e2e.test.", dns.TypeA)
		expectDNS(t, "20.1.10.10.in-addr.arpa.", dns.TypePTR)
	})

	t.Run("user changes go through the changelog", func(t *testing.T) {
		out := startDaemon(t, bin, dir)
		start := time.Now()
		// The first reconcile runs right after the connection; let it pass so it cannot apply the changes below.
		waitFor(t, 5*time.Second, func() bool { return strings.Contains(out.String(), "Connected to database") })
		time.Sleep(time.Second)

		id := user.create(t, "host-ui.e2e.test", "10.10.1.30")
		if n := changelogRows(t, db, id); n != 1 {
			t.Fatalf("ssl_token wrote %d changelog rows, want 1", n)
		}
		waitDNS(t, "host-ui.e2e.test.", dns.TypeA, "10.10.1.30")
		waitDNS(t, "30.1.10.10.in-addr.arpa.", dns.TypePTR, "host-ui.e2e.test.")

		// No reconcile snapshot ever held host-ui, so only the changelog pass can drop its A.
		user.update(t, id, map[string]any{"hostname": "host-ui2.e2e.test"})
		waitDNS(t, "host-ui2.e2e.test.", dns.TypeA, "10.10.1.30")
		waitDNS(t, "host-ui.e2e.test.", dns.TypeA)
		waitDNS(t, "30.1.10.10.in-addr.arpa.", dns.TypePTR, "host-ui2.e2e.test.")

		user.update(t, id, map[string]any{"hostname": ""})
		waitDNS(t, "host-ui2.e2e.test.", dns.TypeA)
		waitDNS(t, "30.1.10.10.in-addr.arpa.", dns.TypePTR)

		user.update(t, id, map[string]any{"hostname": "host-ui3.e2e.test"})
		waitDNS(t, "host-ui3.e2e.test.", dns.TypeA, "10.10.1.30")
		waitDNS(t, "30.1.10.10.in-addr.arpa.", dns.TypePTR, "host-ui3.e2e.test.")

		user.delete(t, id)
		waitDNS(t, "host-ui3.e2e.test.", dns.TypeA)
		waitDNS(t, "30.1.10.10.in-addr.arpa.", dns.TypePTR)

		if el := time.Since(start); el > changelogWindow {
			t.Fatalf("took %v, a reconcile may have applied the changes instead of the changelog", el)
		}
	})

	t.Run("changelog burst between two passes", func(t *testing.T) {
		// By the time phpipam2dns reads them, the edit row joins no address and carries no ip_addr.
		id := user.create(t, "host-burst.e2e.test", "10.10.1.35")
		user.update(t, id, map[string]any{"hostname": "host-burst2.e2e.test"})
		user.delete(t, id)
		runOnce(t, bin, dir)
		expectDNS(t, "host-burst.e2e.test.", dns.TypeA)
		expectDNS(t, "host-burst2.e2e.test.", dns.TypeA)
		expectDNS(t, "35.1.10.10.in-addr.arpa.", dns.TypePTR)
	})

	t.Run("empty ipaddresses keeps the zones", func(t *testing.T) {
		code.create(t, "host-keep.e2e.test", "10.10.1.40")
		runOnce(t, bin, dir)
		expectDNS(t, "host-keep.e2e.test.", dns.TypeA, "10.10.1.40")

		if _, err := db.Exec("DELETE FROM ipaddresses"); err != nil {
			t.Fatal(err)
		}
		if out := runOnce(t, bin, dir); !strings.Contains(out, "refusing to delete every record") {
			t.Errorf("guard not logged:\n%s", out)
		}
		expectDNS(t, "host-keep.e2e.test.", dns.TypeA, "10.10.1.40")
		expectDNS(t, "40.1.10.10.in-addr.arpa.", dns.TypePTR, "host-keep.e2e.test.")
	})
}

// build compiles phpipam2dns; with GOCOVERDIR set, the binary writes coverage data there on exit.
func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "phpipam2dns")
	args := []string{"build", "-o", bin}
	if os.Getenv("GOCOVERDIR") != "" {
		// atomic matches the unit profile from go test -race, so both merge into one report.
		args = append(args, "-cover", "-covermode=atomic")
	}
	cmd := exec.Command("go", append(args, "..")...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func command(bin, dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LOG_LEVEL=debug")
	return cmd
}

func runOnce(t *testing.T, bin, dir string) string {
	t.Helper()
	out, err := command(bin, dir, "-once").CombinedOutput()
	if err != nil {
		t.Fatalf("phpipam2dns -once: %v\n%s", err, out)
	}
	return string(out)
}

// syncBuffer is written by the daemon's output copier and read by the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startDaemon(t *testing.T, bin, dir string) *syncBuffer {
	t.Helper()
	out := &syncBuffer{}
	cmd := command(bin, dir)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("daemon output:\n%s", out.String())
		}
	})
	return out
}

type ipam struct {
	app string
	hdr http.Header
}

func login(t *testing.T, app, username, password string) ipam {
	t.Helper()
	c := ipam{app: app, hdr: http.Header{}}
	req := c.request(t, http.MethodPost, "user/", nil)
	req.SetBasicAuth(username, password)
	var res struct {
		Data struct{ Token string } `json:"data"`
	}
	c.send(t, req, &res)
	// phpipam-token (not token) lets phpIPAM resolve the user that the changelog row needs.
	c.hdr.Set("Phpipam-Token", res.Data.Token)
	return c
}

func (c ipam) request(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("%s/%s/%s", apiURL, c.app, path), rd)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range c.hdr {
		req.Header[k] = v
	}
	// The API refuses plain HTTP; the stack trusts this header.
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func (c ipam) send(t *testing.T, req *http.Request, res any) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %s %s", req.Method, req.URL.Path, resp.Status, body)
	}
	if res != nil {
		if err := json.Unmarshal(body, res); err != nil {
			t.Fatalf("%s %s: %v: %s", req.Method, req.URL.Path, err, body)
		}
	}
}

func (c ipam) create(t *testing.T, hostname, ip string) string {
	t.Helper()
	var res struct{ ID string }
	c.send(t, c.request(t, http.MethodPost, "addresses/", map[string]any{"subnetId": subnetID, "ip": ip, "hostname": hostname}), &res)
	return res.ID
}

func (c ipam) update(t *testing.T, id string, fields map[string]any) {
	t.Helper()
	c.send(t, c.request(t, http.MethodPatch, "addresses/"+id+"/", fields), nil)
}

func (c ipam) delete(t *testing.T, id string) {
	t.Helper()
	c.send(t, c.request(t, http.MethodDelete, "addresses/"+id+"/", nil), nil)
}

func changelogRows(t *testing.T, db *sql.DB, id string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM changelog WHERE ctype = 'ip_addr' AND coid = ?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// lookup returns the sorted A addresses or PTR targets of name.
func lookup(name string, qtype uint16) ([]string, error) {
	m := new(dns.Msg)
	m.SetQuestion(name, qtype)
	r, err := dns.Exchange(m, dnsAddr)
	if err != nil {
		return nil, err
	}
	got := []string{}
	for _, rr := range r.Answer {
		switch v := rr.(type) {
		case *dns.A:
			got = append(got, v.A.String())
		case *dns.PTR:
			got = append(got, v.Ptr)
		}
	}
	sort.Strings(got)
	return got, nil
}

func checkDNS(t *testing.T, timeout time.Duration, name string, qtype uint16, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	sort.Strings(want)
	var got []string
	var err error
	deadline := time.Now().Add(timeout)
	for {
		got, err = lookup(name, qtype)
		if err == nil && reflect.DeepEqual(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s %s = %v (err %v), want %v", name, dns.TypeToString[qtype], got, err, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// expectDNS checks a state that a finished -once run must have left.
func expectDNS(t *testing.T, name string, qtype uint16, want ...string) {
	t.Helper()
	checkDNS(t, 0, name, qtype, want...)
}

// waitDNS waits for the daemon's next changelog pass (1 s loop).
func waitDNS(t *testing.T, name string, qtype uint16, want ...string) {
	t.Helper()
	checkDNS(t, 3*time.Second, name, qtype, want...)
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
