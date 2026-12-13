package core

import (
	"errors"
	"testing"
)

func TestStateMachineMatrix(t *testing.T) {
	allowed := map[OrderStatus]map[OrderStatus]bool{
		OrderCreated:   {OrderSearching: true, OrderCancelled: true},
		OrderSearching: {OrderAssigned: true, OrderCancelled: true},
		OrderAssigned:  {OrderPickedUp: true, OrderCancelled: true},
		OrderPickedUp:  {OrderInTransit: true, OrderCancelled: true},
		OrderInTransit: {OrderCompleted: true},
		OrderCompleted: {},
		OrderCancelled: {},
	}
	for _, from := range AllOrderStatuses {
		for _, to := range AllOrderStatuses {
			want := allowed[from][to]
			if got := CanTransition(from, to); got != want {
				t.Fatalf("CanTransition(%s,%s) = %v, want %v", from, to, got, want)
			}
			err := ValidateTransition(from, to)
			if want && err != nil {
				t.Fatalf("ValidateTransition(%s,%s) unexpected error: %v", from, to, err)
			}
			if !want && !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("ValidateTransition(%s,%s) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
}

func TestTerminalStates(t *testing.T) {
	if !OrderCompleted.IsTerminal() || !OrderCancelled.IsTerminal() {
		t.Fatal("completed and cancelled must be terminal")
	}
	if OrderInTransit.IsTerminal() {
		t.Fatal("in transit is not terminal")
	}
}

func TestAllowedTransitionsAreSortedCopies(t *testing.T) {
	first := AllowedTransitions(OrderCreated)
	if len(first) != 2 {
		t.Fatalf("expected 2 transitions, got %v", first)
	}
	first[0] = "MUTATED"
	second := AllowedTransitions(OrderCreated)
	if second[0] == "MUTATED" {
		t.Fatal("AllowedTransitions must return a defensive copy")
	}
	if _, ok := orderTransitions[OrderCreated]; !ok {
		t.Fatal("expected map entry")
	}
}
