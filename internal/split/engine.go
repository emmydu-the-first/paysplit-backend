package split

import (
	"errors"
	"fmt"
	"sort"
)

type AmountType string

const (
	AmountFixed      AmountType = "fixed"
	AmountPercentage AmountType = "percentage"
)

type Rule struct {
	ID                    string
	Priority              int
	AmountType            AmountType
	FixedAmountKobo       int64
	PercentageBasisPoints int64
}

type Allocation struct {
	RuleID     string `json:"rule_id"`
	Priority   int    `json:"priority"`
	AmountKobo int64  `json:"amount_kobo"`
}

type Result struct {
	Allocations     []Allocation `json:"allocations"`
	GrossAmountKobo int64        `json:"gross_amount_kobo"`
	AllocatedKobo   int64        `json:"allocated_kobo"`
	UnallocatedKobo int64        `json:"unallocated_kobo"`
}

var (
	ErrInvalidGrossAmount = errors.New("gross amount must be greater than zero")
	ErrInvalidRule        = errors.New("split rule is invalid")
	ErrFixedOverAllocation = errors.New("fixed split rules exceed the available amount")
	ErrPercentageOverAllocation = errors.New("percentage split rules exceed 100 percent")
)

// Calculate applies fixed rules first, then percentage rules against the
// remaining amount. Percentage rounding uses largest remainder when the
// percentage rules consume exactly 100 percent. Any intentionally unassigned
// remainder stays in the user's main wallet.
func Calculate(grossAmountKobo int64, rules []Rule) (Result, error) {
	if grossAmountKobo <= 0 {
		return Result{}, ErrInvalidGrossAmount
	}

	ordered := append([]Rule(nil), rules...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Priority != ordered[j].Priority {
			return ordered[i].Priority < ordered[j].Priority
		}
		return ordered[i].ID < ordered[j].ID
	})

	seen := make(map[string]struct{}, len(ordered))
	var fixedTotal int64
	var percentageTotal int64
	for _, rule := range ordered {
		if rule.ID == "" {
			return Result{}, fmt.Errorf("%w: rule ID is required", ErrInvalidRule)
		}
		if _, exists := seen[rule.ID]; exists {
			return Result{}, fmt.Errorf("%w: duplicate rule ID %q", ErrInvalidRule, rule.ID)
		}
		seen[rule.ID] = struct{}{}

		switch rule.AmountType {
		case AmountFixed:
			if rule.FixedAmountKobo <= 0 || rule.PercentageBasisPoints != 0 {
				return Result{}, fmt.Errorf("%w: fixed rule %q must have only a positive fixed amount", ErrInvalidRule, rule.ID)
			}
			if rule.FixedAmountKobo > grossAmountKobo-fixedTotal {
				return Result{}, ErrFixedOverAllocation
			}
			fixedTotal += rule.FixedAmountKobo
		case AmountPercentage:
			if rule.PercentageBasisPoints <= 0 || rule.PercentageBasisPoints > 10000 || rule.FixedAmountKobo != 0 {
				return Result{}, fmt.Errorf("%w: percentage rule %q must have basis points from 1 to 10000", ErrInvalidRule, rule.ID)
			}
			if rule.PercentageBasisPoints > 10000-percentageTotal {
				return Result{}, ErrPercentageOverAllocation
			}
			percentageTotal += rule.PercentageBasisPoints
		default:
			return Result{}, fmt.Errorf("%w: unknown amount type %q", ErrInvalidRule, rule.AmountType)
		}
	}

	remainingAfterFixed := grossAmountKobo - fixedTotal
	allocations := make(map[string]int64, len(ordered))
	for _, rule := range ordered {
		if rule.AmountType == AmountFixed {
			allocations[rule.ID] = rule.FixedAmountKobo
		}
	}

	type fractionalRemainder struct {
		id       string
		priority int
		remainder int64
	}
	fractions := make([]fractionalRemainder, 0)
	var percentageAllocated int64
	for _, rule := range ordered {
		if rule.AmountType != AmountPercentage {
			continue
		}
		// Divide before multiplying to avoid overflowing int64.
		whole := (remainingAfterFixed / 10000) * rule.PercentageBasisPoints
		fraction := ((remainingAfterFixed % 10000) * rule.PercentageBasisPoints) / 10000
		amount := whole + fraction
		remainder := ((remainingAfterFixed % 10000) * rule.PercentageBasisPoints) % 10000
		allocations[rule.ID] = amount
		percentageAllocated += amount
		fractions = append(fractions, fractionalRemainder{
			id: rule.ID, priority: rule.Priority, remainder: remainder,
		})
	}

	if percentageTotal == 10000 && len(fractions) > 0 {
		leftover := remainingAfterFixed - percentageAllocated
		sort.Slice(fractions, func(i, j int) bool {
			if fractions[i].remainder != fractions[j].remainder {
				return fractions[i].remainder > fractions[j].remainder
			}
			if fractions[i].priority != fractions[j].priority {
				return fractions[i].priority < fractions[j].priority
			}
			return fractions[i].id < fractions[j].id
		})
		for i := int64(0); i < leftover; i++ {
			allocations[fractions[i%int64(len(fractions))].id]++
		}
	}

	result := Result{GrossAmountKobo: grossAmountKobo}
	for _, rule := range ordered {
		amount := allocations[rule.ID]
		if amount == 0 {
			continue
		}
		result.Allocations = append(result.Allocations, Allocation{
			RuleID: rule.ID, Priority: rule.Priority, AmountKobo: amount,
		})
		result.AllocatedKobo += amount
	}
	result.UnallocatedKobo = grossAmountKobo - result.AllocatedKobo
	return result, nil
}
