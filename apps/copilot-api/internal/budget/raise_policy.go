package budget

import (
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

var ErrInvalidRaisePolicy = errors.New("invalid budget raise policy")

type raisePolicy struct {
	StepUSD           int
	CapUSD            int
	AllowedAmountsUSD []int
}

func loadRaisePolicy() (raisePolicy, error) {
	value := func(name, fallback string) string {
		if s, ok := os.LookupEnv(name); ok {
			return s
		}
		return fallback
	}
	capUSD, err := strconv.Atoi(value("BUDGET_RAISE_CAP_USD", "750"))
	if err != nil || capUSD <= 0 || capUSD > math.MaxInt32/2 {
		return raisePolicy{}, fmt.Errorf("%w: BUDGET_RAISE_CAP_USD", ErrInvalidRaisePolicy)
	}
	p := raisePolicy{CapUSD: capUSD}
	for s := range strings.SplitSeq(value("BUDGET_RAISE_AMOUNTS_USD", "150,300"), ",") {
		amount, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || amount <= 0 || amount > capUSD || slices.Contains(p.AllowedAmountsUSD, amount) {
			return raisePolicy{}, fmt.Errorf("%w: BUDGET_RAISE_AMOUNTS_USD", ErrInvalidRaisePolicy)
		}
		p.AllowedAmountsUSD = append(p.AllowedAmountsUSD, amount)
	}
	slices.Sort(p.AllowedAmountsUSD)
	p.StepUSD = p.AllowedAmountsUSD[0]
	return p, nil
}

func (p raisePolicy) remainingRaises(currentUSD int) int {
	return max(0, (p.CapUSD-currentUSD)/p.StepUSD)
}

func (p raisePolicy) refusal(currentUSD int, remainingCents int64, amountUSD int) string {
	if amountUSD > p.CapUSD-currentUSD {
		return "cap_reached"
	}
	if remainingCents >= int64(amountUSD)*100 {
		return "remaining_too_high"
	}
	return ""
}
