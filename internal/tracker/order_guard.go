package tracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// ErrDuplicateOrder means an order key already exists in the source of truth
// or is reserved by an accepted in-process request.
var ErrDuplicateOrder = errors.New("duplicate ecommerce order")

// OrderKey is the Matomo ecommerce order identity.
type OrderKey struct {
	SiteID  int64
	OrderID string
}

// OrderFactSource resolves existing order identities from the system of
// record. Missing keys are omitted or mapped to false.
type OrderFactSource interface {
	FindExistingOrders(ctx context.Context, keys []OrderKey) (map[OrderKey]bool, error)
}

// OrderGuard combines source-backed existence checks with process-local
// reservations for accepted but not yet terminal orders.
type OrderGuard struct {
	source   OrderFactSource
	mu       sync.Mutex
	checked  map[OrderKey]bool
	reserved map[OrderKey]bool
}

// NewOrderGuard creates an order uniqueness guard.
func NewOrderGuard(source OrderFactSource) *OrderGuard {
	return &OrderGuard{
		source:   source,
		checked:  make(map[OrderKey]bool),
		reserved: make(map[OrderKey]bool),
	}
}

// Reserve confirms a key is absent and atomically reserves it for this
// process. The reservation remains until Release is called.
func (g *OrderGuard) Reserve(ctx context.Context, key OrderKey) error {
	if key.SiteID <= 0 || key.OrderID == "" {
		return fmt.Errorf("invalid order key")
	}

	g.mu.Lock()
	if g.reserved[key] {
		g.mu.Unlock()
		return ErrDuplicateOrder
	}
	if exists, checked := g.checked[key]; checked {
		delete(g.checked, key)
		if exists {
			g.mu.Unlock()
			return ErrDuplicateOrder
		}
		g.reserved[key] = true
		g.mu.Unlock()
		return nil
	}
	g.mu.Unlock()

	if g.source == nil {
		return fmt.Errorf("order fact source is not configured")
	}
	facts, err := g.source.FindExistingOrders(ctx, []OrderKey{key})
	if err != nil {
		return fmt.Errorf("find existing orders: %w", err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.checked, key)
	if facts[key] {
		return ErrDuplicateOrder
	}
	if g.reserved[key] {
		return ErrDuplicateOrder
	}
	g.reserved[key] = true
	return nil
}

// Prefetch records source-backed existence for all distinct cold keys with one
// read. It does not reserve them; per-hit Reserve still decides request order.
func (g *OrderGuard) Prefetch(ctx context.Context, keys []OrderKey) error {
	unique := make(map[OrderKey]struct{}, len(keys))
	for _, key := range keys {
		if key.SiteID > 0 && key.OrderID != "" {
			unique[key] = struct{}{}
		}
	}

	g.mu.Lock()
	missing := make([]OrderKey, 0, len(unique))
	for key := range unique {
		if _, checked := g.checked[key]; !checked && !g.reserved[key] {
			missing = append(missing, key)
		}
	}
	g.mu.Unlock()
	if len(missing) == 0 {
		return nil
	}
	slices.SortFunc(missing, func(left, right OrderKey) int {
		if left.SiteID < right.SiteID {
			return -1
		}
		if left.SiteID > right.SiteID {
			return 1
		}
		return strings.Compare(left.OrderID, right.OrderID)
	})
	if g.source == nil {
		return fmt.Errorf("order fact source is not configured")
	}
	facts, err := g.source.FindExistingOrders(ctx, missing)
	if err != nil {
		return fmt.Errorf("find existing orders: %w", err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	for _, key := range missing {
		if !g.reserved[key] {
			g.checked[key] = facts[key]
		}
	}
	return nil
}

// Release removes an in-process reservation without changing source facts.
func (g *OrderGuard) Release(key OrderKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.reserved, key)
	delete(g.checked, key)
}

// Commit ends the in-process reservation after the order write and all
// companion state publication have reached terminal success. The next intake
// checks the durable source again instead of retaining process-local facts.
func (g *OrderGuard) Commit(key OrderKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.reserved, key)
	delete(g.checked, key)
}

// DiscardPrefetched removes request-scoped source facts that were not
// consumed by Reserve (for example, because the corresponding Bulk child was
// invalid). Active reservations are untouched.
func (g *OrderGuard) DiscardPrefetched(keys []OrderKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, key := range keys {
		delete(g.checked, key)
	}
}
