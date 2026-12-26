package addresses

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/go-tangra/go-tangra-ipam/v4/internal/authz"
	"github.com/go-tangra/go-tangra-ipam/v4/internal/ipnet"
	"github.com/go-tangra/go-tangra-ipam/v4/internal/repo"
)

const (
	// maxSuggest caps how many addresses one suggestion returns.
	maxSuggest = 256
	// suggestBatch is how many candidates are checked at the same time.
	suggestBatch = 32
	// maxSuggestProbes caps how many addresses one suggestion probes, on top of
	// the requested count.
	maxSuggestProbes = 256
	// suggestBudget bounds a whole suggestion.
	suggestBudget = 15 * time.Second
	// pingTimeout and portTimeout bound the checks of one address.
	pingTimeout = 1500 * time.Millisecond
	portTimeout = time.Second
)

// defaultProbePorts is the small port set a suggestion scans to tell an in-use
// address apart from a truly free one.
var defaultProbePorts = []int{22, 80, 443, 3389, 8080}

// CheckState is the outcome of one availability check of an address.
type CheckState string

// Check outcomes. Unverified means the check could not run (no prober, no
// socket, out of time): it says nothing about the address.
const (
	CheckFree       CheckState = "free"
	CheckInUse      CheckState = "in_use"
	CheckUnverified CheckState = "unverified"
)

// SuggestedAddress is an unrecorded address with its live check results.
type SuggestedAddress struct {
	Address string     `json:"address"`
	Ping    CheckState `json:"ping"`
	Ports   CheckState `json:"ports"`
}

// rank orders suggestions: verified free, not verifiable, in use.
func (a SuggestedAddress) rank() int {
	switch {
	case a.Ping == CheckInUse || a.Ports == CheckInUse:
		return 2
	case a.Ping == CheckFree && a.Ports == CheckFree:
		return 0
	default:
		return 1
	}
}

// Suggestions is the result of Suggest.
type Suggestions struct {
	Addresses        []SuggestedAddress
	TotalUnallocated int64
}

// Verified returns the addresses that passed every check.
func (s Suggestions) Verified() []string {
	out := []string{}
	for _, a := range s.Addresses {
		if a.rank() == 0 {
			out = append(out, a.Address)
		}
	}
	return out
}

// Suggest proposes up to count addresses of subnetID that a user can pick.
// Candidates are the lowest hosts not recorded anywhere in the tenant, not the
// gateway, not carved off and not in skip; each is pinged and port-scanned.
// Verified free addresses come first; when there are too few, unverified and
// then in-use ones follow, labelled as such. Nothing is recorded.
func (s *Service) Suggest(ctx context.Context, subj authz.Subjects, subnetID string, count int, skip []string) (Suggestions, error) {
	res := Suggestions{Addresses: []SuggestedAddress{}}
	if err := authz.RequireTenant(subj, subj.TenantID); err != nil {
		return res, err
	}
	if count <= 0 {
		return res, nil
	}
	count = min(count, maxSuggest)
	sub, err := s.st.GetSubnet(ctx, subj.TenantID, subnetID)
	if err != nil {
		return res, mapErr(err)
	}
	exclude, err := s.allocatedSet(ctx, subj.TenantID, subnetID, nil)
	if err != nil {
		return res, err
	}
	if _, res.TotalUnallocated, err = ipnet.FreeHosts(sub.CIDR, exclude, sub.Gateway, s.skipFirst, s.skipLast, 0); err != nil {
		return res, err
	}
	for _, a := range skip {
		exclude[a] = true
	}

	probeCtx, cancel := context.WithTimeout(ctx, suggestBudget)
	defer cancel()
	var found []SuggestedAddress
	verified := 0
	for verified < count && len(found) < count+maxSuggestProbes && probeCtx.Err() == nil {
		ips, _, err := ipnet.FreeHosts(sub.CIDR, exclude, sub.Gateway, s.skipFirst, s.skipLast, suggestBatch)
		if err != nil {
			return res, err
		}
		if len(ips) == 0 {
			break
		}
		batch := make([]string, len(ips))
		for i, ip := range ips {
			batch[i] = ip.String()
			exclude[batch[i]] = true
		}
		checked, err := s.checkBatch(probeCtx, subj.TenantID, batch)
		if err != nil {
			if ctx.Err() == nil && probeCtx.Err() != nil {
				break // out of budget: answer with what is known
			}
			return res, err
		}
		usable := 0
		for _, a := range checked {
			switch a.rank() {
			case 0:
				verified++
				usable++
			case 1:
				usable++
			}
		}
		found = append(found, checked...)
		// A prober that cannot verify this batch will not verify the next one.
		if usable > 0 && verified == 0 && usable >= count {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].rank() < found[j].rank() })
	res.Addresses = append(res.Addresses, found[:min(count, len(found))]...)
	return res, nil
}

// SuggestAvailableAddresses returns only the verified free addresses of
// Suggest. Without any prober it returns the unrecorded addresses as they are.
func (s *Service) SuggestAvailableAddresses(ctx context.Context, subj authz.Subjects, subnetID string, count int, skip []string) ([]string, error) {
	res, err := s.Suggest(ctx, subj, subnetID, count, skip)
	if err != nil || count <= 0 {
		return nil, err
	}
	if s.ping != nil || s.scan != nil {
		return res.Verified(), nil
	}
	out := make([]string, 0, len(res.Addresses))
	for _, a := range res.Addresses {
		out = append(out, a.Address)
	}
	return out, nil
}

// checkBatch checks ips at the same time and returns the unrecorded ones in
// order. The allocated set covers only the subnet itself, so an address
// recorded in an overlapping subnet (parent or child) is dropped here.
func (s *Service) checkBatch(ctx context.Context, tenantID string, ips []string) ([]SuggestedAddress, error) {
	results := make([]SuggestedAddress, len(ips))
	errs := make([]error, len(ips))
	var wg sync.WaitGroup
	for i, ip := range ips {
		wg.Go(func() {
			_, err := s.st.FindAddress(ctx, tenantID, ip)
			switch {
			case err == nil: // recorded: leave the result empty
			case errors.Is(err, repo.ErrNotFound):
				results[i] = s.check(ctx, ip)
			default:
				errs[i] = err
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out := make([]SuggestedAddress, 0, len(ips))
	for _, r := range results {
		if r.Address != "" {
			out = append(out, r)
		}
	}
	return out, nil
}

// check runs the ping and the port scan of one address side by side.
func (s *Service) check(ctx context.Context, ip string) SuggestedAddress {
	res := SuggestedAddress{Address: ip}
	var wg sync.WaitGroup
	wg.Go(func() { res.Ping = s.checkPing(ctx, ip) })
	wg.Go(func() { res.Ports = s.checkPorts(ctx, ip) })
	wg.Wait()
	return res
}

func (s *Service) checkPing(ctx context.Context, ip string) CheckState {
	if s.ping == nil {
		return CheckUnverified
	}
	pctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	alive, _, err := s.ping.Ping(pctx, ip)
	switch {
	case alive:
		return CheckInUse
	case ctx.Err() != nil:
		return CheckUnverified // cut short by the budget or the caller
	case err != nil && !errors.Is(err, context.DeadlineExceeded):
		return CheckUnverified
	}
	return CheckFree // silent for the whole pingTimeout
}

func (s *Service) checkPorts(ctx context.Context, ip string) CheckState {
	if s.scan == nil {
		return CheckUnverified
	}
	open, err := s.scan.Scan(ctx, ip, defaultProbePorts, portTimeout)
	switch {
	case len(open) > 0:
		return CheckInUse
	case err != nil || ctx.Err() != nil:
		return CheckUnverified
	}
	return CheckFree
}
