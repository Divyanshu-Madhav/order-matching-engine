// Package risk is a tiny in-memory risk/limits checker.
//
// Rules enforced per-account (defaults applied when no explicit limits set):
//   - max notional exposure per order:    $1,000,000
//   - max open notional across all orders: $5,000,000
//   - max order quantity:                 1,000,000 units
//   - account balance >= notional for BUY orders
//
// All state is in-memory; persistence is out of scope. Thread-safe.
package risk

import (
	"errors"
	"strings"
	"sync"
)

type Limits struct {
	MaxOrderNotional float64
	MaxOpenNotional  float64
	MaxOrderQty      uint64
}

func defaultLimits() Limits {
	return Limits{
		MaxOrderNotional: 1_000_000,
		MaxOpenNotional:  5_000_000,
		MaxOrderQty:      1_000_000,
	}
}

type account struct {
	balance      float64
	openNotional float64
	limits       Limits
}

type Engine struct {
	mu       sync.Mutex
	accounts map[string]*account
}

func New() *Engine {
	return &Engine{accounts: make(map[string]*account)}
}

func (e *Engine) get(id string) *account {
	a, ok := e.accounts[id]
	if !ok {
		a = &account{balance: 10_000_000, limits: defaultLimits()}
		e.accounts[id] = a
	}
	return a
}

// SetBalance overrides an account balance (e.g. seeding for tests).
func (e *Engine) SetBalance(id string, balance float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.get(id).balance = balance
}

// SetLimits overrides limits for an account.
func (e *Engine) SetLimits(id string, l Limits) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.get(id).limits = l
}

// Snapshot returns a copy of an account's state.
func (e *Engine) Snapshot(id string) (balance, openNotional float64, limits Limits) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.get(id)
	return a.balance, a.openNotional, a.limits
}

var (
	ErrBadSide        = errors.New("risk: invalid side")
	ErrQtyZero        = errors.New("risk: quantity must be > 0")
	ErrPriceForLimit  = errors.New("risk: limit order requires positive price")
	ErrOrderTooLarge  = errors.New("risk: order quantity exceeds per-order limit")
	ErrNotionalCap    = errors.New("risk: order notional exceeds per-order cap")
	ErrOpenCap        = errors.New("risk: would exceed open notional cap")
	ErrInsufficient   = errors.New("risk: insufficient balance for buy")
)

// CheckAndReserve validates the order and reserves notional/balance. Returns
// nil if the order may proceed; the caller must call Settle/Release after the
// engine responds.
//
// For market orders we use price=referencePrice (caller supplies a marker
// price for the symbol, or 0 to skip the notional check on market orders).
func (e *Engine) CheckAndReserve(account, side, otype string, price float64, qty uint64, refPrice float64) error {
	side = strings.ToUpper(side)
	otype = strings.ToUpper(otype)
	if side != "BUY" && side != "SELL" {
		return ErrBadSide
	}
	if qty == 0 {
		return ErrQtyZero
	}
	if otype == "LIMIT" && price <= 0 {
		return ErrPriceForLimit
	}

	effPrice := price
	if otype == "MARKET" {
		effPrice = refPrice
	}
	notional := effPrice * float64(qty)

	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.get(account)

	if qty > a.limits.MaxOrderQty {
		return ErrOrderTooLarge
	}
	if notional > a.limits.MaxOrderNotional {
		return ErrNotionalCap
	}
	if a.openNotional+notional > a.limits.MaxOpenNotional {
		return ErrOpenCap
	}
	if side == "BUY" && notional > 0 && notional > a.balance {
		return ErrInsufficient
	}

	a.openNotional += notional
	if side == "BUY" {
		a.balance -= notional
	}
	return nil
}

// Release reverses a prior reservation (e.g. when the engine call fails).
func (e *Engine) Release(account, side string, price float64, qty uint64) {
	notional := price * float64(qty)
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.get(account)
	a.openNotional -= notional
	if a.openNotional < 0 {
		a.openNotional = 0
	}
	if strings.ToUpper(side) == "BUY" {
		a.balance += notional
	}
}
