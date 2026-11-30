package main

import (
	"context"
	"errors"
	"fmt"

	log "github.com/sirupsen/logrus"
)

// AddressRecord is one phpIPAM address that carries a hostname.
type AddressRecord struct {
	Hostname string `json:"hostname"`
	IP       string `json:"ip"`
}

// Snapshot maps phpIPAM address id to its DNS-relevant fields.
type Snapshot map[int]AddressRecord

// Change is one DNS operation on a phpIPAM address.
type Change struct {
	ID int
	AddressRecord
}

// DNSUpdater is the subset of NSUpdater the reconciler drives.
type DNSUpdater interface {
	Ensure(hostname string, ip string) error
	Delete(hostname string, ip string) error
}

var errEmptySnapshot = errors.New("ipaddresses returned no hostname while the previous snapshot had some, refusing to delete every record")

// LoadSnapshot reads every address with a hostname.
// The phpIPAM API writes no changelog row (no active user), so the changelog alone misses API changes.
// ponytail: full read, one DNS update per address, state.json rewritten in place; a full sweep stalls
// at ~100k addresses. Upgrade path: batch updates per zone, checkpoint the sweep, atomic state write,
// incremental read on editDate.
func (i *IpamDB) LoadSnapshot(ctx context.Context) (Snapshot, error) {
	rows, err := i.db.QueryContext(ctx, `
	SELECT id, hostname, INET_NTOA(ip_addr)
	  FROM ipaddresses
	  WHERE hostname IS NOT NULL AND hostname <> '' AND INET_NTOA(ip_addr) IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("query ipaddresses: %w", err)
	}
	defer rows.Close()

	snap := Snapshot{}
	for rows.Next() {
		var id int
		var rec AddressRecord
		if err := rows.Scan(&id, &rec.Hostname, &rec.IP); err != nil {
			return nil, fmt.Errorf("scan ipaddresses: %w", err)
		}
		snap[id] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ipaddresses: %w", err)
	}
	return snap, nil
}

// Plan is the DNS work needed to move from one snapshot to the next.
type Plan struct {
	Deletes []Change
	Ensures []Change
}

// Diff computes the plan from prev to cur; an empty prev (first run) ensures every row.
// Deletes clear every A of a hostname and every PTR of an IP, so any current row sharing a
// deleted hostname or IP is ensured again after the deletes.
func Diff(prev, cur Snapshot) (Plan, error) {
	var plan Plan
	if len(cur) == 0 && len(prev) > 0 {
		return plan, errEmptySnapshot
	}
	touchedHost := map[string]bool{}
	touchedIP := map[string]bool{}
	for id, old := range prev {
		if rec, ok := cur[id]; ok && rec == old {
			continue
		}
		plan.Deletes = append(plan.Deletes, Change{id, old})
		touchedHost[old.Hostname] = true
		touchedIP[old.IP] = true
	}
	for id, rec := range cur {
		if old, ok := prev[id]; !ok || old != rec || touchedHost[rec.Hostname] || touchedIP[rec.IP] {
			plan.Ensures = append(plan.Ensures, Change{id, rec})
		}
	}
	return plan, nil
}

// Apply runs the plan, deletes first, and returns the snapshot to diff against next time:
// cur, minus failed ensures and with failed deletes restored, so both are retried.
func (p Plan) Apply(u DNSUpdater, cur Snapshot) Snapshot {
	next := make(Snapshot, len(cur))
	for id, rec := range cur {
		next[id] = rec
	}
	for _, c := range p.Deletes {
		log.Infof("reconcile delete hostname:%v ip:%v", c.Hostname, c.IP)
		if err := u.Delete(c.Hostname, c.IP); err != nil {
			log.Errorf("reconcile delete hostname:%v ip:%v: %v", c.Hostname, c.IP, err)
			next[c.ID] = c.AddressRecord
		}
	}
	for _, c := range p.Ensures {
		log.Debugf("reconcile ensure hostname:%v ip:%v", c.Hostname, c.IP)
		if err := u.Ensure(c.Hostname, c.IP); err != nil {
			log.Errorf("reconcile ensure hostname:%v ip:%v: %v", c.Hostname, c.IP, err)
			delete(next, c.ID)
		}
	}
	return next
}

// Equal reports whether two snapshots hold the same records.
func (s Snapshot) Equal(o Snapshot) bool {
	if len(s) != len(o) {
		return false
	}
	for id, rec := range s {
		if r, ok := o[id]; !ok || r != rec {
			return false
		}
	}
	return true
}
