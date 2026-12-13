package core

import (
	"fmt"
	"sort"
)

// AllOrderStatuses lists every state exactly once.
var AllOrderStatuses = []OrderStatus{
	OrderCreated, OrderSearching, OrderAssigned, OrderPickedUp,
	OrderInTransit, OrderCompleted, OrderCancelled,
}

// orderTransitions is the single source of truth for the order state machine.
var orderTransitions = map[OrderStatus][]OrderStatus{
	OrderCreated:   {OrderSearching, OrderCancelled},
	OrderSearching: {OrderAssigned, OrderCancelled},
	OrderAssigned:  {OrderPickedUp, OrderCancelled},
	OrderPickedUp:  {OrderInTransit, OrderCancelled},
	OrderInTransit: {OrderCompleted},
	OrderCompleted: {},
	OrderCancelled: {},
}

// ValidOrderStatus reports whether s is a known state.
func ValidOrderStatus(s OrderStatus) bool {
	_, ok := orderTransitions[s]
	return ok
}

// IsTerminal reports whether no further transition is possible.
func (s OrderStatus) IsTerminal() bool { return len(orderTransitions[s]) == 0 }

// AllowedTransitions returns a copy of the legal next states, sorted for
// deterministic API responses.
func AllowedTransitions(s OrderStatus) []OrderStatus {
	out := append([]OrderStatus(nil), orderTransitions[s]...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// CanTransition reports whether from -> to is legal.
func CanTransition(from, to OrderStatus) bool {
	for _, candidate := range orderTransitions[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// ValidateTransition returns a descriptive error for an illegal transition.
func ValidateTransition(from, to OrderStatus) error {
	if !ValidOrderStatus(from) {
		return fmt.Errorf("%w: unknown current status %q", ErrInvalidTransition, from)
	}
	if !ValidOrderStatus(to) {
		return fmt.Errorf("%w: unknown target status %q", ErrInvalidTransition, to)
	}
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s (allowed: %v)", ErrInvalidTransition, from, to, AllowedTransitions(from))
	}
	return nil
}
