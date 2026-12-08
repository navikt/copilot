package vertexproxy

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
	ErrCapExceeded  = errors.New("monthly or job cap exceeded")
	ErrAboveCeiling = errors.New("cap above platform ceiling needs platform approval")
	ErrDuplicate    = errors.New("call already reserved")
	ErrUnknownCall  = errors.New("unknown or already closed call")
)

// Ledger reserves spend before a call and closes it after. Amounts are micro-USD in int64.
// A Postgres ledger shared with the Copilot spend replaces MemLedger before more than one replica runs.
type Ledger interface {
	// Reserve holds amount against the team's cap for the UTC month of now and against the job's cap, a tenth of
	// the team's. It must be atomic across callers.
	// commit writes the admission audit row; an error means no hold. A Postgres ledger writes the admission row itself inside its own transaction; the callback is the in-memory seam.
	Reserve(ctx context.Context, team, jobID, callID string, amount int64, now time.Time, commit func() error) error
	// Settle closes the call at the actual cost. The unspent part is refunded; an overrun refunds nothing and is returned.
	Settle(ctx context.Context, callID string, actual int64) (overrun int64, err error)
	// Release refunds the whole hold. Only for refusals where no charge can exist.
	Release(ctx context.Context, callID string) error
	// Keep closes the call and keeps the whole hold, for ambiguous outcomes.
	Keep(ctx context.Context, callID string) error
}

// CapChange is the audit row for a cap edit.
type CapChange struct {
	Who, Reason string
	When        time.Time
	Team        string
	Old, New    int64
}

type hold struct {
	team, month, job string
	amount           int64
}

// MemLedger is a single-process Ledger. shortcut: memory only, lost on restart; use the shared Postgres ledger before prod.
type MemLedger struct {
	mu      sync.Mutex
	caps    map[string]int64
	used    map[string]int64 // team|month
	jobUsed map[string]int64 // team|job, across months: a job's cap does not reset
	open    map[string]hold
	seen    map[string]bool
	changes []CapChange
}

func NewMemLedger() *MemLedger {
	return &MemLedger{caps: map[string]int64{}, used: map[string]int64{}, jobUsed: map[string]int64{}, open: map[string]hold{}, seen: map[string]bool{}}
}

func (l *MemLedger) capFor(team string) int64 {
	if c, ok := l.caps[team]; ok {
		return c
	}
	return DefaultCapMicroUSD
}

// SetCap lets a team change its own cap with a reason, up to the platform ceiling. The logged row is the only record.
func (l *MemLedger) SetCap(team string, newCap int64, who, reason string, now time.Time) error {
	if strings.TrimSpace(team) == "" || newCap <= 0 || strings.TrimSpace(who) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("cap, who and reason are required")
	}
	if newCap > PlatformCeilingMicroUSD {
		return ErrAboveCeiling
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.changes = append(l.changes, CapChange{who, reason, now.UTC(), team, l.capFor(team), newCap})
	l.caps[team] = newCap
	return nil
}

func (l *MemLedger) Reserve(_ context.Context, team, jobID, callID string, amount int64, now time.Time, commit func() error) error {
	if team == "" || jobID == "" || callID == "" || amount <= 0 {
		return errors.New("invalid reservation")
	}
	month := now.UTC().Format("2006-01")
	l.mu.Lock()
	if l.seen[callID] {
		l.mu.Unlock()
		return ErrDuplicate
	}
	k, jk := team+"|"+month, team+"|"+jobID
	if l.used[k] > l.capFor(team)-amount || l.jobUsed[jk] > l.capFor(team)/10-amount { // no overflow: amount > 0 and cap <= ceiling
		l.mu.Unlock()
		return ErrCapExceeded
	}
	l.seen[callID] = true // provisional: blocks replays and counts against the cap, but cannot be closed yet
	l.used[k] += amount
	l.jobUsed[jk] += amount
	l.mu.Unlock()
	ok := false
	defer func() { // commit runs unlocked; an error or a panic rolls the provisional charge back
		l.mu.Lock()
		defer l.mu.Unlock()
		if ok {
			l.open[callID] = hold{team, month, jobID, amount}
			return
		}
		delete(l.seen, callID)
		l.used[k] -= amount
		l.jobUsed[jk] -= amount
	}()
	if commit != nil {
		if err := commit(); err != nil {
			return err
		}
	}
	ok = true
	return nil
}

func (l *MemLedger) take(callID string) (hold, error) {
	h, ok := l.open[callID]
	if !ok {
		return hold{}, ErrUnknownCall
	}
	delete(l.open, callID)
	return h, nil
}

func (l *MemLedger) Settle(_ context.Context, callID string, actual int64) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, err := l.take(callID)
	if err != nil {
		return 0, err
	}
	if actual < 0 {
		return 0, errors.New("negative usage") // hold stays charged: take already closed it without refund
	}
	if actual >= h.amount { // overrun: the real cost counts against the month, the refund is zero
		l.used[h.team+"|"+h.month] += actual - h.amount
		l.jobUsed[h.team+"|"+h.job] += actual - h.amount
		return actual - h.amount, nil
	}
	l.used[h.team+"|"+h.month] -= h.amount - actual // refund against the stored month, not now
	l.jobUsed[h.team+"|"+h.job] -= h.amount - actual
	return 0, nil
}

func (l *MemLedger) Release(_ context.Context, callID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, err := l.take(callID)
	if err != nil {
		return err
	}
	l.used[h.team+"|"+h.month] -= h.amount
	l.jobUsed[h.team+"|"+h.job] -= h.amount
	return nil
}

func (l *MemLedger) Keep(_ context.Context, callID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.take(callID)
	return err
}

// Changes returns a copy of the cap audit rows.
func (l *MemLedger) Changes() []CapChange {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]CapChange(nil), l.changes...)
}
