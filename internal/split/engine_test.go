package split

import (
	"errors"
	"reflect"
	"testing"
)

func TestCalculateFixedThenPercentage(t *testing.T) {
	result, err := Calculate(100000, []Rule{
		{ID: "rent", Priority: 1, AmountType: AmountFixed, FixedAmountKobo: 20000},
		{ID: "savings", Priority: 2, AmountType: AmountPercentage, PercentageBasisPoints: 5000},
	})
	if err != nil {
		t.Fatalf("Calculate() error = %v", err)
	}
	if result.AllocatedKobo != 60000 || result.UnallocatedKobo != 40000 {
		t.Fatalf("unexpected totals: allocated=%d unallocated=%d", result.AllocatedKobo, result.UnallocatedKobo)
	}
	want := []Allocation{
		{RuleID: "rent", Priority: 1, AmountKobo: 20000},
		{RuleID: "savings", Priority: 2, AmountKobo: 40000},
	}
	if !reflect.DeepEqual(result.Allocations, want) {
		t.Fatalf("allocations = %#v, want %#v", result.Allocations, want)
	}
}

func TestCalculateDistributesRoundingRemainderForFullPercentage(t *testing.T) {
	result, err := Calculate(101, []Rule{
		{ID: "a", Priority: 1, AmountType: AmountPercentage, PercentageBasisPoints: 3333},
		{ID: "b", Priority: 2, AmountType: AmountPercentage, PercentageBasisPoints: 3333},
		{ID: "c", Priority: 3, AmountType: AmountPercentage, PercentageBasisPoints: 3334},
	})
	if err != nil {
		t.Fatalf("Calculate() error = %v", err)
	}
	if result.AllocatedKobo != 101 || result.UnallocatedKobo != 0 {
		t.Fatalf("expected full allocation, got allocated=%d unallocated=%d", result.AllocatedKobo, result.UnallocatedKobo)
	}
	if result.Allocations[2].AmountKobo != 34 {
		t.Fatalf("largest-remainder allocation = %d, want 34", result.Allocations[2].AmountKobo)
	}
}

func TestCalculateSortsDeterministically(t *testing.T) {
	result, err := Calculate(1000, []Rule{
		{ID: "z", Priority: 5, AmountType: AmountFixed, FixedAmountKobo: 100},
		{ID: "b", Priority: 1, AmountType: AmountFixed, FixedAmountKobo: 100},
		{ID: "a", Priority: 1, AmountType: AmountFixed, FixedAmountKobo: 100},
	})
	if err != nil {
		t.Fatalf("Calculate() error = %v", err)
	}
	want := []string{"a", "b", "z"}
	for i, allocation := range result.Allocations {
		if allocation.RuleID != want[i] {
			t.Fatalf("allocation[%d].RuleID = %q, want %q", i, allocation.RuleID, want[i])
		}
	}
}

func TestCalculateRejectsFixedOverAllocation(t *testing.T) {
	_, err := Calculate(100, []Rule{
		{ID: "one", AmountType: AmountFixed, FixedAmountKobo: 60},
		{ID: "two", AmountType: AmountFixed, FixedAmountKobo: 50},
	})
	if !errors.Is(err, ErrFixedOverAllocation) {
		t.Fatalf("error = %v, want ErrFixedOverAllocation", err)
	}
}

func TestCalculateRejectsPercentageOverAllocation(t *testing.T) {
	_, err := Calculate(100, []Rule{
		{ID: "one", AmountType: AmountPercentage, PercentageBasisPoints: 7000},
		{ID: "two", AmountType: AmountPercentage, PercentageBasisPoints: 4000},
	})
	if !errors.Is(err, ErrPercentageOverAllocation) {
		t.Fatalf("error = %v, want ErrPercentageOverAllocation", err)
	}
}

func TestCalculateRejectsInvalidRule(t *testing.T) {
	_, err := Calculate(100, []Rule{
		{ID: "bad", AmountType: AmountPercentage, PercentageBasisPoints: 10001},
	})
	if !errors.Is(err, ErrInvalidRule) {
		t.Fatalf("error = %v, want ErrInvalidRule", err)
	}
}

func TestCalculateRejectsNonPositiveGrossAmount(t *testing.T) {
	_, err := Calculate(0, nil)
	if !errors.Is(err, ErrInvalidGrossAmount) {
		t.Fatalf("error = %v, want ErrInvalidGrossAmount", err)
	}
}

func TestCalculateHandlesMaximumInt64WithoutOverflow(t *testing.T) {
	maxAmount := int64(1<<63 - 1)
	result, err := Calculate(maxAmount, []Rule{
		{ID: "all", AmountType: AmountPercentage, PercentageBasisPoints: 10000},
	})
	if err != nil {
		t.Fatalf("Calculate() error = %v", err)
	}
	if result.AllocatedKobo != maxAmount || result.UnallocatedKobo != 0 {
		t.Fatalf("unexpected totals for maximum int64: allocated=%d unallocated=%d", result.AllocatedKobo, result.UnallocatedKobo)
	}
}
