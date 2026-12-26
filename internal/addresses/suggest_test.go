package addresses

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-tangra/go-tangra-ipam/v4/internal/repo"
	"github.com/go-tangra/go-tangra-ipam/v4/internal/store"
)

// silentPinger behaves like the real one on a dead host: it waits for the
// deadline and may report it as an error.
type silentPinger struct{ calls atomic.Int32 }

func (p *silentPinger) Ping(ctx context.Context, _ string) (bool, int, error) {
	p.calls.Add(1)
	<-ctx.Done()
	return false, 0, ctx.Err()
}

func addrs(s Suggestions) []string {
	out := []string{}
	for _, a := range s.Addresses {
		out = append(out, a.Address)
	}
	return out
}

func eq(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSuggestRanksAndLabels(t *testing.T) {
	svc, st, _ := newSvc(t)
	// newSvc carves one off each end: .2-.5 are candidates of the /29.
	sid := makeSubnet(t, st, "10.0.0.0/29", "")
	svc.SetProbers(&fakePinger{alive: map[string]bool{"10.0.0.2": true}}, &fakeScanner{open: map[string][]int{"10.0.0.3": {22}}})
	res, err := svc.Suggest(context.Background(), subj(), sid, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, addrs(res), "10.0.0.4", "10.0.0.5", "10.0.0.2", "10.0.0.3") // in use last
	eq(t, res.Verified(), "10.0.0.4", "10.0.0.5")
	if res.Addresses[2].Ping != CheckInUse || res.Addresses[3].Ports != CheckInUse || res.TotalUnallocated != 4 {
		t.Fatalf("res = %+v", res)
	}
	// Skipped addresses are passed over but still count as unallocated.
	res, _ = svc.Suggest(context.Background(), subj(), sid, 1, []string{"10.0.0.4"})
	eq(t, addrs(res), "10.0.0.5")
	if res.TotalUnallocated != 4 {
		t.Fatalf("total = %d", res.TotalUnallocated)
	}
}

// An address recorded in a child subnet is never proposed from the parent,
// even when the whole first batch is recorded there.
func TestSuggestSkipsAddressesOfOverlappingSubnets(t *testing.T) {
	svc, st, _ := newSvc(t)
	parent := makeSubnet(t, st, "10.0.0.0/24", "")
	child := makeSubnet(t, st, "10.0.0.0/25", "")
	for i := 2; i < 50; i++ {
		if err := st.CreateAddress(context.Background(), store.IPAddress{TenantID: "t1", Address: "10.0.0." + strconv.Itoa(i), SubnetID: child}); err != nil {
			t.Fatal(err)
		}
	}
	svc.SetProbers(&fakePinger{}, &fakeScanner{})
	res, err := svc.Suggest(context.Background(), subj(), parent, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, addrs(res), "10.0.0.50", "10.0.0.51")
}

func TestSuggestUnverifiedIsNotFree(t *testing.T) {
	svc, st, _ := newSvc(t)
	sid := makeSubnet(t, st, "10.0.0.0/24", "")
	svc.SetProbers(errProber{}, &fakeScanner{})
	res, err := svc.Suggest(context.Background(), subj(), sid, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Addresses) != 2 || res.Addresses[0].Ping != CheckUnverified || res.Addresses[0].Ports != CheckFree || len(res.Verified()) != 0 {
		t.Fatalf("res = %+v", res)
	}
}

// A silent host is free after one ping timeout, and candidates are checked
// side by side rather than one after another.
func TestSuggestSilentHostsInParallel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, st, _ := newSvc(t)
		sid := makeSubnet(t, st, "10.0.0.0/24", "")
		svc.SetProbers(&silentPinger{}, &fakeScanner{})
		start := time.Now()
		res, err := svc.Suggest(context.Background(), subj(), sid, 5, nil)
		if err != nil || len(res.Verified()) != 5 {
			t.Fatalf("res = %+v, %v", res, err)
		}
		if d := time.Since(start); d != pingTimeout {
			t.Fatalf("took %v", d)
		}
	})
}

// Every host answers on a port: the search is bounded by probes and time.
func TestSuggestBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, st, _ := newSvc(t)
		sid := makeSubnet(t, st, "10.0.0.0/16", "")
		p := &silentPinger{}
		svc.SetProbers(p, busyScanner{})
		start := time.Now()
		res, err := svc.Suggest(context.Background(), subj(), sid, 5, nil)
		if err != nil || len(res.Addresses) != 5 || len(res.Verified()) != 0 {
			t.Fatalf("res = %+v, %v", res, err)
		}
		if d := time.Since(start); d > suggestBudget || p.calls.Load() > 5+maxSuggestProbes+suggestBatch {
			t.Fatalf("took %v, %d pings", d, p.calls.Load())
		}
	})
}

func TestSuggestErrors(t *testing.T) {
	svc, st, _ := newSvc(t)
	sid := makeSubnet(t, st, "10.0.0.0/24", "")
	for _, fail := range []string{"find", "list"} {
		broken := New(brokenStore{st, fail}, nil, 0, 0)
		if _, err := broken.Suggest(context.Background(), subj(), sid, 1, nil); !errors.Is(err, errStore) {
			t.Errorf("%s: err = %v", fail, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Suggest(ctx, subj(), sid, 1, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

type busyScanner struct{}

func (busyScanner) Scan(context.Context, string, []int, time.Duration) ([]int, error) {
	return []int{443}, nil
}

var errStore = errors.New("store down")

// brokenStore fails one of the reads a suggestion needs.
type brokenStore struct {
	repo.Store
	fail string
}

func (b brokenStore) FindAddress(ctx context.Context, tenantID, address string) (store.IPAddress, error) {
	if b.fail == "find" {
		return store.IPAddress{}, errStore
	}
	return b.Store.FindAddress(ctx, tenantID, address)
}

func (b brokenStore) ListAllocatedAddresses(ctx context.Context, tenantID, subnetID string) ([]string, error) {
	if b.fail == "list" {
		return nil, errStore
	}
	return b.Store.ListAllocatedAddresses(ctx, tenantID, subnetID)
}
