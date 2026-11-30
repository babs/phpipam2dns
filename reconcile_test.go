package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

type call struct{ op, host, ip string }

type fakeUpdater struct {
	calls []call
	fail  map[string]bool // hostname -> fail every operation on it
}

func (f *fakeUpdater) op(op, h, ip string) error {
	f.calls = append(f.calls, call{op, h, ip})
	if f.fail[h] {
		return errors.New("refused")
	}
	return nil
}
func (f *fakeUpdater) Ensure(h, ip string) error { return f.op("ensure", h, ip) }
func (f *fakeUpdater) Delete(h, ip string) error { return f.op("delete", h, ip) }

func ids(cs []Change) []int {
	out := []int{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	sort.Ints(out)
	return out
}

func eqInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

var (
	a       = AddressRecord{"a.example.", "192.0.2.1"}
	b       = AddressRecord{"b.example.", "192.0.2.2"}
	a2      = AddressRecord{"a2.example.", "192.0.2.1"}
	aMoved  = AddressRecord{"a.example.", "192.0.2.9"}
	aRR     = AddressRecord{"a.example.", "192.0.2.3"}
	bSameIP = AddressRecord{"b2.example.", "192.0.2.2"}
)

func TestDiff(t *testing.T) {
	tests := []struct {
		name        string
		prev, cur   Snapshot
		wantDeletes []int
		wantEnsures []int
	}{
		{"first run ensures all", nil, Snapshot{1: a, 2: b}, []int{}, []int{1, 2}},
		{"no change", Snapshot{1: a, 2: b}, Snapshot{1: a, 2: b}, []int{}, []int{}},
		{"empty to empty", Snapshot{}, Snapshot{}, []int{}, []int{}},
		{"api add", Snapshot{1: a}, Snapshot{1: a, 2: b}, []int{}, []int{2}},
		{"api delete", Snapshot{1: a, 2: b}, Snapshot{1: a}, []int{2}, []int{}},
		{"rename keeps ip", Snapshot{1: a}, Snapshot{1: a2}, []int{1}, []int{1}},
		{"ip change keeps name", Snapshot{1: a}, Snapshot{1: aMoved}, []int{1}, []int{1}},
		{"rename and readdress", Snapshot{1: a}, Snapshot{1: b}, []int{1}, []int{1}},
		{"delete one of round robin re-ensures sibling", Snapshot{1: a, 3: aRR}, Snapshot{3: aRR}, []int{1}, []int{3}},
		{"delete re-ensures row sharing ip", Snapshot{2: b, 4: bSameIP}, Snapshot{4: bSameIP}, []int{2}, []int{4}},
		{"untouched rows stay out", Snapshot{1: a, 2: b}, Snapshot{1: a2, 2: b}, []int{1}, []int{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Diff(tt.prev, tt.cur)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d := ids(got.Deletes); !eqInts(d, tt.wantDeletes) {
				t.Errorf("deletes = %v, want %v", d, tt.wantDeletes)
			}
			if e := ids(got.Ensures); !eqInts(e, tt.wantEnsures) {
				t.Errorf("ensures = %v, want %v", e, tt.wantEnsures)
			}
		})
	}
}

func TestDiffRefusesEmptySnapshot(t *testing.T) {
	for _, prev := range []Snapshot{{1: a}, {1: a, 2: b}} {
		for _, cur := range []Snapshot{nil, {}} {
			plan, err := Diff(prev, cur)
			if !errors.Is(err, errEmptySnapshot) {
				t.Fatalf("prev %v: err = %v, want errEmptySnapshot", prev, err)
			}
			if len(plan.Deletes)+len(plan.Ensures) != 0 {
				t.Fatalf("plan not empty: %+v", plan)
			}
		}
	}
}

func TestSnapshotEqual(t *testing.T) {
	tests := []struct {
		name string
		x, y Snapshot
		want bool
	}{
		{"both empty", nil, Snapshot{}, true},
		{"same", Snapshot{1: a}, Snapshot{1: a}, true},
		{"value changed", Snapshot{1: a}, Snapshot{1: a2}, false},
		{"other id", Snapshot{1: a}, Snapshot{2: a}, false},
		{"size differs", Snapshot{1: a}, Snapshot{1: a, 2: b}, false},
	}
	for _, tt := range tests {
		if got := tt.x.Equal(tt.y); got != tt.want {
			t.Errorf("%s: Equal = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestApplyDeletesFirst(t *testing.T) {
	f := &fakeUpdater{}
	Plan{
		Deletes: []Change{{1, AddressRecord{"old.example.", "192.0.2.1"}}},
		Ensures: []Change{{1, AddressRecord{"new.example.", "192.0.2.1"}}},
	}.Apply(f, Snapshot{1: {"new.example.", "192.0.2.1"}})
	want := []call{{"delete", "old.example.", "192.0.2.1"}, {"ensure", "new.example.", "192.0.2.1"}}
	if len(f.calls) != len(want) || f.calls[0] != want[0] || f.calls[1] != want[1] {
		t.Fatalf("calls = %v, want %v", f.calls, want)
	}
}

func TestApplyFailuresAreRetried(t *testing.T) {
	tests := []struct {
		name      string
		prev, cur Snapshot
		fail      string
	}{
		{"failed ensure of new row", Snapshot{}, Snapshot{2: b}, b.Hostname},
		{"failed delete of removed row", Snapshot{1: a, 2: b}, Snapshot{2: b}, a.Hostname},
		{"failed delete of renamed row", Snapshot{1: a}, Snapshot{1: a2}, a.Hostname},
		{"failed ensure of renamed row", Snapshot{1: a}, Snapshot{1: a2}, a2.Hostname},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := Diff(tt.prev, tt.cur)
			if err != nil {
				t.Fatal(err)
			}
			next := plan.Apply(&fakeUpdater{fail: map[string]bool{tt.fail: true}}, tt.cur)
			retry, err := Diff(next, tt.cur)
			if err != nil {
				t.Fatal(err)
			}
			f := &fakeUpdater{}
			final := retry.Apply(f, tt.cur)
			if len(f.calls) == 0 {
				t.Fatalf("failure on %s was not retried", tt.fail)
			}
			if !final.Equal(tt.cur) {
				t.Fatalf("after retry snapshot = %v, want %v", final, tt.cur)
			}
		})
	}
	// A clean apply leaves nothing to redo.
	next := Plan{Ensures: []Change{{2, b}}}.Apply(&fakeUpdater{}, Snapshot{2: b})
	if p, _ := Diff(next, Snapshot{2: b}); len(p.Deletes)+len(p.Ensures) != 0 {
		t.Fatalf("clean apply left work: %+v", p)
	}
}

func TestStateAddressesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"maxid":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewState(path)
	if s.MaxId != 42 || s.Addresses != nil {
		t.Fatalf("legacy state loaded as %+v", s)
	}
	s.SetAddresses(Snapshot{7: {"host.example.", "192.0.2.42"}}).Save()
	got := NewState(path)
	if got.MaxId != 42 || !got.Addresses.Equal(Snapshot{7: {"host.example.", "192.0.2.42"}}) {
		t.Fatalf("reloaded state = %+v", got)
	}
}

func TestStateSetMaxIdMarksDirty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewState(path)
	s.SetMaxId(0).Save()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unchanged maxid wrote the state: %v", err)
	}
	s.SetMaxId(5).Save()
	if got := NewState(path); got.MaxId != 5 {
		t.Fatalf("maxid = %d, want 5", got.MaxId)
	}
}
